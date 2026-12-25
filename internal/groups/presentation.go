// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	msg "github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
)

// PresentationBatch limits the number of summaries read and documents saved
// in one transaction. A replica owns the work only until that transaction ends.
const PresentationBatch = 25

type presentationQueries interface {
	StartPresentation(context.Context, dbgen.StartPresentationParams) (dbgen.StartPresentationRow, error)
	LockPresentationBatch(context.Context, int64) (int64, error)
	NextPresentationSource(context.Context, int64) (dbgen.NextPresentationSourceRow, error)
	PresentationGroups(context.Context, dbgen.PresentationGroupsParams) ([]int64, error)
	PresentationInputs(context.Context, dbgen.PresentationInputsParams) (dbgen.PresentationInputsRow, error)
	SavePresentation(context.Context, dbgen.SavePresentationParams) error
	CheckpointPresentation(context.Context, dbgen.CheckpointPresentationParams) error
}

// Presentation is the complete document stored by groups at creation.
type Presentation = msg.Presentation

func presentationOf(in dbgen.PresentationInputsRow, legacy bool) (Presentation, error) {
	var doc messageprofiles.Document
	if err := json.Unmarshal(in.Document, &doc); err != nil {
		return Presentation{}, err
	}
	previous := routing.LegacyPresentation(in.MessageLayout, in.MessageLabels, in.GroupKey, in.SeverityLabel, in.TeamLabel)
	p := Presentation{Route: in.RoutePublicID, Language: in.Language, SnoozeDurations: in.SnoozeDurationsSeconds,
		Root: in.TemplateRootMessage.String, Line: in.TemplateLine.String, AckTimeout: in.TemplateAckTimeoutNotice.String,
		TimeZone: in.TimeZone, WorkdayStart: in.WorkdayStart, WeekStart: in.WeekStart, SeverityLabel: in.SeverityLabel,
		TeamLabel: in.TeamLabel, InstanceLabels: in.InstanceLabels, Exclusions: in.MessageLabelExclusions,
		OwnLabels: previous.OwnLabels, OwnLayout: previous.OwnLayout, Labels: previous.Labels, DisplayGroupKey: in.GroupKey}
	var err error
	if legacy {
		p.Styles, p.Exclusions = messageprofiles.PreviousStyles(), []string{}
		p.Channels, err = messageprofiles.FreezeLegacy(doc, previous, in.RuleIds)
		return p, err
	}
	if err := json.Unmarshal(in.MessageStatusStyles, &p.Styles); err != nil {
		return Presentation{}, err
	}
	var differences messageprofiles.Differences
	if len(in.MessageOverrides) > 0 {
		if err := json.Unmarshal(in.MessageOverrides, &differences); err != nil {
			return Presentation{}, err
		}
	} else if in.SystemKey.String == messageprofiles.Compact && (previous.OwnLabels || previous.OwnLayout) {
		edits := previous.Changes(messageprofiles.Legacy{}, true, nil)
		differences, err = messageprofiles.ApplyLegacy(doc, differences, differences, edits)
		if err != nil {
			return Presentation{}, err
		}
	}
	p.Channels, err = messageprofiles.Freeze(doc, differences, in.RuleIds)
	if err != nil {
		return Presentation{}, err
	}
	p.Layouts = make(map[string]routing.MessageLayout, len(p.Channels))
	var compact *messageprofiles.Differences
	if in.SystemKey.String == messageprofiles.Compact {
		compact = &differences
	}
	for name, c := range p.Channels {
		p.Layouts[name] = routing.PinnedLayout(c, name, previous, compact)
	}
	return p, nil
}

func pinPresentation(ctx context.Context, q presentationQueries, orgID, id int64, legacy bool) error {
	in, err := q.PresentationInputs(ctx, dbgen.PresentationInputsParams{OrgID: orgID, AlertGroupID: id, Legacy: legacy})
	if err != nil {
		return fmt.Errorf("read Alert Group presentation sources: %w", err)
	}
	p, err := presentationOf(in, legacy)
	if err != nil {
		return fmt.Errorf("resolve Alert Group presentation: %w", err)
	}
	doc, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return q.SavePresentation(ctx, dbgen.SavePresentationParams{
		OrgID: orgID, AlertGroupID: id, Legacy: legacy, RouteID: in.RouteID, RouteRevision: in.RouteRevision,
		OrganizationRevision: in.OrganizationRevision, ProfileID: in.ProfileID, ProfileRevision: in.ProfileRevision,
		ContentRevision: in.ContentRevision, FormatVersion: in.FormatVersion, Document: doc,
	})
}

// BackfillPresentations advances one cursor. A change after reading the source
// makes the conditional checkpoint a no-op and starts another sweep. Other
// replicas skip this Organization and a failed commit leaves no partial batch.
func (s *Service) BackfillPresentations(ctx context.Context) (bool, error) {
	var work bool
	err := s.store.InTx(ctx, func(q Queries) error {
		if _, err := q.LockPresentationBatch(ctx, s.orgID); errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		d, err := q.NextPresentationSource(ctx, s.orgID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ids, err := q.PresentationGroups(ctx, dbgen.PresentationGroupsParams{
			OrgID: s.orgID, Source: d.Source, SourceID: d.SourceID, AfterGroupID: d.AfterGroupID, BatchSize: PresentationBatch,
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := pinPresentation(ctx, q, s.orgID, id, true); err != nil {
				return err
			}
			d.AfterGroupID = id
		}
		work = true
		return q.CheckpointPresentation(ctx, dbgen.CheckpointPresentationParams{
			OrgID: s.orgID, Source: d.Source, SourceID: d.SourceID, Revision: d.Revision, AfterGroupID: d.AfterGroupID,
			Finished: len(ids) < PresentationBatch,
		})
	})
	return work && err == nil, err
}

// RunPresentationBackfill starts immediately and polls for late writes even
// after an empty sweep. In development the same poll applies committed
// template results without executing a template or enqueuing a delivery.
func (s *Service) RunPresentationBackfill(ctx context.Context, ticks <-chan time.Time, renderer *msg.Renderer) {
	for ctx.Err() == nil {
		work, err := s.BackfillPresentations(ctx)
		if s.development && renderer != nil {
			n, resultErr := renderer.ApplyProfileResults(ctx, PresentationBatch, func(ctx context.Context, tx msg.DBTX, id int64, at time.Time, detail string) error {
				return RecordSystemEntry(ctx, tx, SystemEntry{OrgID: s.orgID, AlertGroupID: id, At: at, System: SystemFallbackTemplateUsed, Detail: detail})
			})
			if resultErr != nil && ctx.Err() == nil {
				s.log.Log(ctx, logging.ProfileResultFailed)
			}
			work = work || n == PresentationBatch
		}
		if work {
			continue
		}
		if err != nil && ctx.Err() == nil {
			s.log.Log(ctx, logging.PresentationBackfillFailed)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}
