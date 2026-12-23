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

// Presentation is independent of its sources. The legacy column on the row
// selects the previous heading, Alert lines and template semantics. A later
// Destination uses its own channel from the same creation, even after Reopen.
type Presentation struct {
	Channels        map[string]messageprofiles.Channel `json:"channels"`
	Styles          messageprofiles.Styles             `json:"status_styles"`
	Exclusions      []string                           `json:"label_exclusions"`
	Route           string                             `json:"route"`
	Language        string                             `json:"language"`
	SnoozeDurations []int64                            `json:"snooze_durations_seconds"`
	Root            string                             `json:"template_root_message"`
	Line            string                             `json:"template_line"`
	AckTimeout      string                             `json:"template_ack_timeout_notice"`
	OwnLabels       bool                               `json:"own_message_labels"`
	OwnLayout       bool                               `json:"own_message_layout"`
	Labels          []string                           `json:"message_labels"`
	TimeZone        string                             `json:"time_zone"`
	WorkdayStart    string                             `json:"workday_start"`
	WeekStart       string                             `json:"week_start"`
	SeverityLabel   string                             `json:"severity_label"`
	TeamLabel       string                             `json:"team_label"`
	InstanceLabels  []string                           `json:"instance_labels"`
}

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
		OwnLabels: previous.OwnLabels, OwnLayout: previous.OwnLayout, Labels: previous.Labels}
	var differences messageprofiles.Differences
	if legacy {
		// Bind the computed 0.2.5 layout too. Only the two flags above
		// describe ownership. Never carry a candidate palette into this view.
		previous.OwnLabels, previous.OwnLayout = true, true
		p.Styles, p.Exclusions = messageprofiles.PreviousStyles(), []string{}
	} else {
		if err := json.Unmarshal(in.MessageStatusStyles, &p.Styles); err != nil {
			return Presentation{}, err
		}
		if len(in.MessageOverrides) > 0 {
			if err := json.Unmarshal(in.MessageOverrides, &differences); err != nil {
				return Presentation{}, err
			}
		}
	}
	var err error
	if legacy || len(in.MessageOverrides) == 0 && in.SystemKey.String == messageprofiles.Compact && (previous.OwnLabels || previous.OwnLayout) {
		edits := previous.Changes(messageprofiles.Legacy{}, true, nil)
		differences, err = messageprofiles.ApplyLegacy(doc, differences, differences, edits)
		if err != nil {
			return Presentation{}, err
		}
	}
	p.Channels, err = messageprofiles.Freeze(doc, differences, in.RuleIds)
	return p, err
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
// after an empty sweep. It never invokes a renderer or enqueues a delivery.
func (s *Service) RunPresentationBackfill(ctx context.Context, ticks <-chan time.Time) {
	for ctx.Err() == nil {
		work, err := s.BackfillPresentations(ctx)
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
