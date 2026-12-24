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
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	msg "github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
)

// PresentationBatch limits the number of summaries read and documents saved
// in one transaction. A replica owns the work only until that transaction ends.
const PresentationBatch = 25

type presentationQueries interface {
	StartPresentation(context.Context, int64) (bool, error)
	BeginPresentationActivation(context.Context) error
	PresentationCandidate(context.Context, dbgen.PresentationCandidateParams) (dbgen.PresentationCandidateRow, error)
	RetainedPresentationClaims(context.Context, dbgen.RetainedPresentationClaimsParams) (dbgen.RetainedPresentationClaimsRow, error)
	RepairPresentationGap(context.Context, int64) (int64, error)
	LockPresentationActivation(context.Context, int64) (int64, error)
	ActivatePresentations(context.Context, dbgen.ActivatePresentationsParams) (int64, error)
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
		pinLayouts(&p, previous, nil)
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
	var compact *messageprofiles.Differences
	if in.SystemKey.String == messageprofiles.Compact {
		compact = &differences
	}
	pinLayouts(&p, previous, compact)
	return p, nil
}

func pinLayouts(p *Presentation, previous messageprofiles.Legacy, compact *messageprofiles.Differences) {
	p.Layouts = make(map[string]routing.MessageLayout, len(p.Channels))
	for name, c := range p.Channels {
		p.Layouts[name] = routing.PinnedLayout(c, name, previous, compact)
	}
}

// PinFixturePresentation lets the dev dashboard load fixture capture the
// same presentation as grouping, in the transaction inserting the summary.
func PinFixturePresentation(ctx context.Context, tx pgx.Tx, orgID, id int64) error {
	q := newQueries(tx)
	legacy, err := q.StartPresentation(ctx, orgID)
	if err != nil {
		return fmt.Errorf("lock the presentation phase: %w", err)
	}
	return pinPresentation(ctx, q, orgID, id, legacy)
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

// A REPEATABLE READ database default would hide work committed between
// the first snapshot and the exclusive lock. Select the isolation before
// any snapshots are taken, even on an installation with that default.
func (q pgQueries) BeginPresentationActivation(ctx context.Context) error {
	_, err := q.exec.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED")
	return err
}

// ActivatePresentations attempts the one-way switch, returning true only
// after observing or committing the active phase. The candidate read is
// advisory. It avoids a retained-summary scan while old replicas are live.
// A gap restarts a bounded sweep. While holding the exclusive lock we only
// check the final tail, in a new READ COMMITTED snapshot after taking it.
func (s *Service) ActivatePresentations(ctx context.Context, replica string) (bool, error) {
	var active bool
	err := s.store.InTx(ctx, func(q Queries) error {
		if err := q.BeginPresentationActivation(ctx); err != nil {
			return err
		}
		candidate, err := q.PresentationCandidate(ctx, dbgen.PresentationCandidateParams{
			OrgID: s.orgID, ReplicaID: replica, LiveSince: s.real.Now().UTC().Add(-keyring.LiveExpiry),
		})
		if err != nil {
			return err
		}
		if !candidate.Eligible {
			active = candidate.Phase == "active"
			return nil
		}
		scan := s.real.Now().UTC()
		claims, err := q.RetainedPresentationClaims(ctx, dbgen.RetainedPresentationClaimsParams{
			OrgID: s.orgID, RealNow: scan, LiveSince: scan.Add(-keyring.LiveExpiry),
		})
		if err != nil || !claims.Supported {
			return err
		}
		if repaired, err := q.RepairPresentationGap(ctx, s.orgID); err != nil || repaired != 0 {
			return err
		}
		if _, err := q.LockPresentationActivation(ctx, s.orgID); errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		now := s.real.Now().UTC()
		if now.Before(scan) {
			return nil
		}
		n, err := q.ActivatePresentations(ctx, dbgen.ActivatePresentationsParams{
			ClaimRevision: candidate.ClaimRevision, Retained: claims.Retained,
			OrgID: s.orgID, ReplicaID: replica, RealNow: now,
			LiveSince: pgtype.Timestamptz{Time: now.Add(-keyring.LiveExpiry), Valid: true},
		})
		active = n == 1
		return err
	})
	return active && err == nil, err
}

// RunPresentationBackfill starts immediately and polls for late writes even
// after an empty sweep. Once activation commits the same poll applies
// template results without executing a template or enqueuing a delivery.
func (s *Service) RunPresentationBackfill(ctx context.Context, ticks <-chan time.Time, renderer *msg.Renderer, replica string) {
	var active bool
	for ctx.Err() == nil {
		var work bool
		var err error
		if !active {
			work, err = s.BackfillPresentations(ctx)
			if !work && err == nil {
				active, err = s.ActivatePresentations(ctx, replica)
			}
		}
		if active && renderer != nil {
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
