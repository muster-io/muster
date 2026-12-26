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
	"github.com/jackc/pgx/v5/pgconn"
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
	PresentationActivationTail(context.Context, int64) ([]dbgen.PresentationActivationTailRow, error)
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

// Start the short wait only after the preflight scans. It also bounds
// waits for individual documents if another worker is already saving one.
func (q pgQueries) LockPresentationActivation(ctx context.Context, orgID int64) (int64, error) {
	if _, err := q.exec.Exec(ctx, "SET LOCAL lock_timeout = '250ms'"); err != nil {
		return 0, err
	}
	return q.Queries.LockPresentationActivation(ctx, orgID)
}

// ActivatePresentations attempts the one-way switch, returning true only
// after observing or committing the active phase.
func (s *Service) ActivatePresentations(ctx context.Context, replica string) (bool, error) {
	return s.activatePresentations(ctx, replica, &activationScan{})
}

// A single worker can retry without walking the history for each group
// created while it was scanning. These are two independent proofs:
//   - Retained lease deadlines remain valid at the same claim revision
//     and with a nondecreasing real clock. Recheck owners at the switch.
//   - Once the gap scan succeeds every new or moved group, common change
//     and lost pin leaves a checkpoint until reconciled. The phase lock
//     orders those writes with the final check of ALL dirty sources.
type activationScan struct {
	last       time.Time
	revision   int64
	retained   []byte
	gapChecked bool
}

func (s *Service) activatePresentations(ctx context.Context, replica string, scan *activationScan) (bool, error) {
	var active, busy bool
	err := s.store.InTx(ctx, func(q Queries) error {
		if err := q.BeginPresentationActivation(ctx); err != nil {
			return err
		}
		start := s.real.Now().UTC()
		candidate, err := q.PresentationCandidate(ctx, dbgen.PresentationCandidateParams{
			OrgID: s.orgID, ReplicaID: replica, LiveSince: start.Add(-keyring.LiveExpiry),
		})
		if err != nil {
			return err
		}
		if candidate.ClaimRevision != scan.revision || start.Before(scan.last) {
			*scan = activationScan{}
		}
		// A gap repair can commit the scan without reaching the lock.
		// Keep its time before any return that can retain the deadlines.
		scan.last = start
		if !candidate.Eligible {
			// A large batch can take multiple transactions. No lease
			// evidence or absence of dirty work authorizes this attempt.
			active = candidate.Phase == "active"
			return nil
		}
		if scan.retained == nil {
			claims, err := q.RetainedPresentationClaims(ctx, dbgen.RetainedPresentationClaimsParams{
				OrgID: s.orgID, RealNow: start, LiveSince: start.Add(-keyring.LiveExpiry),
			})
			if err != nil || !claims.Supported {
				return err
			}
			scan.revision, scan.retained = candidate.ClaimRevision, claims.Retained
		}
		if !scan.gapChecked {
			if repaired, err := q.RepairPresentationGap(ctx, s.orgID); err != nil || repaired != 0 {
				return err
			}
			scan.gapChecked = true
		}
		if _, err := q.LockPresentationActivation(ctx, s.orgID); errors.Is(err, pgx.ErrNoRows) {
			*scan = activationScan{}
			return nil
		} else if err != nil {
			pe, ok := errors.AsType[*pgconn.PgError](err)
			busy = ok && pe.Code == "55P03" && ctx.Err() == nil
			return err // the timed-out transaction must roll back
		}
		ready, err := s.presentationTail(ctx, q)
		if err != nil || !ready {
			return err
		}
		now := s.real.Now().UTC()
		if now.Before(start) {
			*scan = activationScan{}
			return nil
		}
		scan.last = now
		n, err := q.ActivatePresentations(ctx, dbgen.ActivatePresentationsParams{
			ClaimRevision: scan.revision, Retained: scan.retained,
			OrgID: s.orgID, ReplicaID: replica, RealNow: now,
			LiveSince: pgtype.Timestamptz{Time: now.Add(-keyring.LiveExpiry), Valid: true},
		})
		active = n == 1
		return err
	})
	if busy {
		return false, nil
	}
	if err != nil {
		*scan = activationScan{}
	}
	return active && err == nil, err
}

// The locked tail is bounded by primary key lookups for four groups.
// The fifth row and any common source require ordinary preparation.
func (s *Service) presentationTail(ctx context.Context, q presentationQueries) (bool, error) {
	tail, err := q.PresentationActivationTail(ctx, s.orgID)
	if err != nil || len(tail) > 4 {
		return false, err
	}
	for _, d := range tail {
		if d.Source != "group" {
			return false, nil
		}
	}
	for _, d := range tail {
		if d.Retained {
			if err := pinPresentation(ctx, q, s.orgID, d.SourceID, true); err != nil {
				return false, err
			}
		}
		if err := q.CheckpointPresentation(ctx, dbgen.CheckpointPresentationParams{
			OrgID: s.orgID, Source: d.Source, SourceID: d.SourceID, Revision: d.Revision, Finished: true,
		}); err != nil {
			return false, err
		}
	}
	return true, nil
}

// RunPresentationBackfill starts immediately and polls for late writes even
// after an empty sweep. Once activation commits the same poll applies
// template results without executing a template or enqueuing a delivery.
// Poll dependent gates only after that commit, even while results keep
// arriving. Run them outside any presentation transaction.
func (s *Service) RunPresentationBackfill(ctx context.Context, ticks <-chan time.Time, renderer *msg.Renderer, replica string,
	afterActivation ...func(context.Context) error,
) {
	poll := true
	var active bool
	var scan activationScan
	for ctx.Err() == nil {
		var work bool
		var err error
		if !active {
			work, err = s.BackfillPresentations(ctx)
			// New groups can keep every batch busy. Try after each
			// successful batch, including the one that cleared a source.
			if err == nil && ctx.Err() == nil {
				active, err = s.activatePresentations(ctx, replica, &scan)
			}
			if err != nil {
				scan = activationScan{}
				work = false
			}
		}
		if active && poll {
			for _, check := range afterActivation {
				if err = check(ctx); err != nil {
					break
				}
			}
			poll = false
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
		if err != nil && ctx.Err() == nil {
			s.log.Log(ctx, logging.PresentationBackfillFailed)
		}
		if work {
			select {
			case <-ticks:
				poll = true
			default:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			poll = true
		}
	}
}
