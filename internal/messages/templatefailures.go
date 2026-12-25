// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/internalalerts"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/metrics"
)

// A part has a stable address even when a compatible edit moves it or
// changes a different block. An empty block identifies a Route-wide slot.
type templatePart struct{ channel, block, slot string }

func (p templatePart) kind() string {
	switch p.slot {
	case TemplateLine, "thread_line":
		return TemplateLine
	case TemplateAckTimeoutNotice:
		return TemplateAckTimeoutNotice
	}
	return TemplateRootMessage
}

func (p templatePart) detail() string {
	return fmt.Sprintf("%s %s %s template failed", p.channel, cmp.Or(p.block, "route"), p.slot)
}

type templateResult struct {
	digest []byte
	failed bool
}

// ProfileAttempt spans all distinct messenger channels of one live render.
// A missing result means the part did not run, never that it succeeded.
type ProfileAttempt struct {
	src      *Source
	serial   int64
	observed pgtype.Int8 // inherited warning at the start of this render
	results  map[templatePart]templateResult
}

func (a *ProfileAttempt) record(part templatePart, source string, failed bool) {
	if a == nil {
		return
	}
	a.results[part] = templateResult{sourceHash(source), failed || a.results[part].failed}
}

func channelName(markup Markup) string {
	switch markup {
	case MarkupPlain:
		return ""
	case MarkupMarkdown:
		return "mattermost"
	case MarkupCommonMark:
		return "bridge"
	case MarkupMrkdwn:
		return "slack"
	case MarkupHTML:
		return "telegram"
	}
	return ""
}

func (p *Presentation) sources() map[templatePart]string {
	sources := map[templatePart]string{}
	for channel, ch := range p.Channels {
		add := func(block, slot, text string) {
			if text != "" {
				sources[templatePart{channel, block, slot}] = text
			}
		}
		add("", TemplateRootMessage, p.Root)
		add("", TemplateAckTimeoutNotice, cmp.Or(p.AckTimeout, deref(ch.AckTimeoutNotice)))
		for _, b := range ch.Blocks {
			if b.Kind == "alerts" && ch.Thread["enabled"] != false {
				add(b.ID, "thread_line", cmp.Or(p.Line, profileString(ch.Thread["template"])))
			}
			if b.Settings["enabled"] == false {
				continue
			}
			source := profileString(b.Settings["template"])
			if b.Kind == "alerts" {
				if p.Line != "" {
					add("", TemplateLine, p.Line)
				} else {
					add(b.ID, TemplateLine, source)
				}
			} else {
				add(b.ID, b.Kind, source)
			}
		}
	}
	return sources
}

// BeginProfileAttempt gives attempts their order before executing the first
// template. Preview never enters this path. A template-free group creates
// neither a sequence value nor a per-render database record.
func (r *Renderer) BeginProfileAttempt(ctx context.Context, db DBTX, src *Source) (*ProfileAttempt, error) {
	p := src.presentation
	if p == nil || !p.Unreadable && !p.Tracked && len(p.sources()) == 0 {
		return nil, nil
	}
	n, err := dbgen.New(db).NextProfileAttempt(ctx, dbgen.NextProfileAttemptParams{OrgID: r.orgID, RouteID: src.Route.ID})
	if err != nil {
		return nil, fmt.Errorf("start profile render: %w", err)
	}
	observed := pgtype.Int8{Int64: n.ObservedGeneration, Valid: n.ObservedGeneration >= 0}
	return &ProfileAttempt{src: src, serial: n.Attempt, observed: observed, results: map[templatePart]templateResult{}}, nil
}

func (a *ProfileAttempt) current(v dbgen.CurrentProfileAttemptRow) bool {
	p := a.src.presentation
	return v.RouteID == a.src.Route.ID && v.ProfileID == p.ProfileID && v.ContentRevision == p.ContentRevision && v.Legacy == p.Legacy && v.Revision == p.Revision && bytes.Equal(v.DocumentHash, p.DocumentHash)
}

func sourceHash(text string) []byte {
	h := sha256.Sum256([]byte(text))
	return h[:]
}

type profileChanges struct {
	recoveredRoute int64 // inherited Route warning whose original slot succeeded
	save           []dbgen.SaveProfileAttemptParams
	retire         []dbgen.RetireProfilePartParams
	transfer       []dbgen.TransferProfilePartParams
	routes         []int64
	failed         []templatePart
	started        []Failure
}

// Reconcile all known slots, including a second channel absent from this
// delivery. Only a proven removal or replacement retires an unexecuted part.
// In particular, an unreadable pin can tell us nothing about prior parts.
func (a *ProfileAttempt) changes(orgID int64, now time.Time, prior []dbgen.ProfileTemplateFailure) profileChanges {
	var out profileChanges
	p := a.src.presentation
	route := a.src.Route.ID
	sources := p.sources()
	old := map[templatePart]dbgen.ProfileTemplateFailure{}
	for _, row := range prior {
		key := templatePart{row.Channel, row.BlockID, row.Slot}
		old[key] = row
		if _, ran := a.results[key]; ran || row.Attempt >= a.serial {
			continue
		}
		src, used := sources[key]
		switch {
		case !p.Unreadable && key.slot != "profile" && (!used || !bytes.Equal(sourceHash(src), row.SourceHash)):
			out.retire = append(out.retire, dbgen.RetireProfilePartParams{OrgID: orgID, AlertGroupID: a.src.ID, Channel: key.channel, BlockID: key.block, Slot: key.slot})
			if row.Since.Valid {
				out.routes = append(out.routes, row.RouteID)
			}
		case row.RouteID != route || row.Revision != p.Revision:
			out.transfer = append(out.transfer, dbgen.TransferProfilePartParams{OrgID: orgID, AlertGroupID: a.src.ID, Channel: key.channel, BlockID: key.block, Slot: key.slot, RouteID: route, Revision: p.Revision})
			if row.Since.Valid && row.RouteID != route {
				out.routes = append(out.routes, row.RouteID, route)
			}
		}
	}
	keys := slices.SortedFunc(maps.Keys(a.results), func(x, y templatePart) int {
		return cmp.Or(cmp.Compare(x.channel, y.channel), cmp.Compare(x.block, y.block), cmp.Compare(x.slot, y.slot))
	})
	for _, key := range keys {
		row := old[key]
		if row.Attempt >= a.serial {
			continue
		}
		res := a.results[key]
		// A successful document read only needs a fence if that document
		// previously failed. Ordinary renders never create synthetic slots.
		if key.slot == "profile" && !res.failed && !row.Since.Valid {
			continue
		}
		update := dbgen.SaveProfileAttemptParams{OrgID: orgID, AlertGroupID: a.src.ID, RouteID: route, ProfileID: p.ProfileID,
			ContentRevision: p.ContentRevision, Legacy: p.Legacy, Revision: p.Revision, Channel: key.channel, BlockID: key.block,
			Slot: key.slot, SourceHash: res.digest, Attempt: a.serial}
		if res.failed {
			out.failed = append(out.failed, key)
			update.Diagnostic = "template_execution_failed"
			if key.slot == "profile" {
				update.Diagnostic = "profile_unreadable"
			}
			if row.Since.Valid && bytes.Equal(row.SourceHash, update.SourceHash) {
				update.Since = row.Since
			} else {
				update.Since = pgtype.Timestamptz{Valid: true, Time: now}
				out.started = append(out.started, Failure{Template: key.kind(), profileDetail: key.detail()})
				out.routes = append(out.routes, route)
			}
		}
		if row.Since.Valid && (row.RouteID != route || !res.failed) {
			out.routes = append(out.routes, row.RouteID, route)
		}
		// ErrorTemplate identifies only the inherited generation this
		// attempt observed. A block with the same projected kind is unrelated.
		if !res.failed && a.src.Route.ErrorTemplate == key.slot && key.block == "" {
			out.recoveredRoute = route
			out.routes = append(out.routes, route)
		}
		out.save = append(out.save, update)
	}
	return out
}

func (c profileChanges) write(ctx context.Context, q *dbgen.Queries) error {
	for _, p := range c.retire {
		if err := q.RetireProfilePart(ctx, p); err != nil {
			return err
		}
	}
	for _, p := range c.transfer {
		if err := q.TransferProfilePart(ctx, p); err != nil {
			return err
		}
	}
	for _, p := range c.save {
		if err := q.SaveProfileAttempt(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// An outcome is deliberately independent of the renderer input. Never
// serialize the document, template text, rendered data or sandbox error.
type profileOutcome struct {
	Channel string `json:"channel"`
	Block   string `json:"block"`
	Slot    string `json:"slot"`
	Digest  []byte `json:"digest"`
	Failed  bool   `json:"failed"`
}

// QueueProfileAttempt appends only to the delivery transaction. Grouping
// can hold a shared Route lock and the group counter at this point. Never
// upgrade that lock, or wait for the Alert Group or its pin from membership.
func (r *Renderer) QueueProfileAttempt(ctx context.Context, db DBTX, a *ProfileAttempt) error {
	p := a.src.presentation
	if len(a.results) == 0 && !p.Tracked {
		return nil
	}
	out := make([]profileOutcome, 0, len(a.results))
	for k, v := range a.results {
		out = append(out, profileOutcome{k.channel, k.block, k.slot, v.digest, v.failed})
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("encode profile outcomes: %w", err)
	}
	return dbgen.New(db).QueueProfileAttempt(ctx, dbgen.QueueProfileAttemptParams{
		OrgID: r.orgID, Attempt: a.serial, AlertGroupID: a.src.ID, RouteID: a.src.Route.ID, ProfileID: p.ProfileID, ContentRevision: p.ContentRevision,
		Legacy: p.Legacy, Revision: p.Revision, DocumentHash: p.DocumentHash, ObservedGeneration: a.observed,
		RenderedAt: r.business.Now().UTC(), Outcomes: raw})
}

// ProfileTimeline delegates the single Timeline write to groups in the
// transaction that accepts a previously committed result.
type ProfileTimeline func(context.Context, DBTX, int64, time.Time, string) error

// ApplyProfileResults shares the presentation poll. A replica can work on
// other groups, but cannot skip the oldest committed result of this group.
// Each application is one short transaction. A rollback leaves it pending.
func (r *Renderer) ApplyProfileResults(ctx context.Context, limit int, record ProfileTimeline) (int, error) {
	var applied int
	var failed error
	params := dbgen.ClaimProfileAttemptParams{OrgID: r.orgID}
	for range limit {
		var attempt int64
		var after func(context.Context)
		err := pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{}, func(tx pgx.Tx) error {
			if err := db.MarkWriter(ctx, tx); err != nil {
				return err
			}
			q := dbgen.New(tx)
			result, err := q.ClaimProfileAttempt(ctx, params)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			attempt = result.Attempt
			after, err = r.applyProfileResult(ctx, tx, result, record)
			if err != nil {
				return err
			}
			return q.FinishProfileAttempt(ctx, dbgen.FinishProfileAttemptParams{OrgID: r.orgID, Attempt: attempt})
		})
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("apply profile template result: %w", err))
			if attempt == 0 || ctx.Err() != nil {
				break
			}
			// Try another group this pass. The failed attempt remains in
			// the earlier-row check, so later attempts of its group wait.
			params.AfterAttempt = attempt
			continue
		}
		if attempt == 0 {
			break
		}
		applied++
		if after != nil {
			after(ctx)
		}
	}
	return applied, failed
}

func (r *Renderer) applyProfileResult(ctx context.Context, db DBTX, result dbgen.ProfileTemplateResult, record ProfileTimeline) (func(context.Context), error) {
	q := dbgen.New(db)
	id := result.AlertGroupID
	routes, err := q.LockProfileRoutes(ctx, dbgen.LockProfileRoutesParams{OrgID: r.orgID, RouteIds: []int64{result.RouteID}, AlertGroupID: id})
	if err != nil {
		return nil, err
	}
	group, err := q.LockProfileGroup(ctx, dbgen.LockProfileGroupParams{OrgID: r.orgID, AlertGroupID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err = q.LockProfilePin(ctx, dbgen.LockProfilePinParams{OrgID: r.orgID, AlertGroupID: id}); errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Take a new snapshot after both waits. A join to the overlay inside
	// either locking query could still see the revision from before the wait.
	now := r.business.Now().UTC()
	v, err := q.CurrentProfileAttempt(ctx, dbgen.CurrentProfileAttemptParams{OrgID: r.orgID, AlertGroupID: id, ClockTime: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	src := &Source{ID: id, PublicID: group, Route: RouteRef{ID: result.RouteID}, presentation: &Presentation{
		ProfileID: result.ProfileID, ContentRevision: result.ContentRevision, Legacy: result.Legacy, Revision: result.Revision, DocumentHash: result.DocumentHash}}
	a := &ProfileAttempt{src: src, serial: result.Attempt, results: map[templatePart]templateResult{}}
	if !a.current(v) {
		return nil, nil
	}
	for _, rt := range routes {
		if rt.ID == result.RouteID {
			src.Route.PublicID = rt.PublicID
			// A previous writer can replace a warning between execution and
			// application with the very same kind, diagnostic and timestamp.
			if result.ObservedGeneration.Valid && rt.Generation == result.ObservedGeneration.Int64 {
				src.Route.ErrorTemplate = rt.Previous
			}
		}
	}
	if src.Route.PublicID == "" {
		return nil, nil
	}
	src.presentation, err = r.pinned(ctx, db, id)
	if err != nil || src.presentation == nil {
		return nil, err
	}
	var outcomes []profileOutcome
	if err := json.Unmarshal(result.Outcomes, &outcomes); err != nil {
		return nil, err
	}
	for _, o := range outcomes {
		a.results[templatePart{o.Channel, o.Block, o.Slot}] = templateResult{o.Digest, o.Failed}
	}
	prior, err := q.ProfileAttempts(ctx, dbgen.ProfileAttemptsParams{OrgID: r.orgID, AlertGroupID: id})
	if err != nil {
		return nil, fmt.Errorf("read profile attempts: %w", err)
	}
	changes := a.changes(r.orgID, result.RenderedAt, prior)
	// A legacy writer may have cleared the Route while these causes
	// remained active. Repair that projection independently of whether
	// the current attempt started a new failure and needs a Timeline entry.
	for _, rt := range routes {
		if rt.Previous == "" && !rt.Deleted && slices.ContainsFunc(prior, func(row dbgen.ProfileTemplateFailure) bool {
			return row.RouteID == rt.ID && row.Since.Valid
		}) {
			changes.routes = append(changes.routes, rt.ID)
		}
	}
	if err := changes.write(ctx, q); err != nil {
		return nil, fmt.Errorf("record profile attempts: %w", err)
	}
	recovered, err := r.projectCauses(ctx, db, routes, changes.routes, changes.recoveredRoute, now)
	if err != nil {
		return nil, err
	}
	for _, failure := range changes.started {
		if err := record(ctx, db, id, now, failure.Detail()); err != nil {
			return nil, err
		}
	}
	route := src.Route.PublicID
	return func(ctx context.Context) {
		for _, part := range changes.failed {
			metrics.TemplateErrors.With(route, "", part.kind()).Inc()
			r.log.Log(ctx, logging.FallbackTemplateUsed, logging.F("route", route), logging.F("group", group), logging.F("template", part.kind()), logging.F("error", part.detail()))
		}
		recovered(ctx)
	}, nil
}

// The compatibility writer already holds this Route lock and names only
// changed slots. Retire an inherited slot immediately, including when it
// was removed and there can never be a subsequent successful render.
// A profile projection remains owned by the individual pinned causes.
func (r *Renderer) retireInheritedTemplate(ctx context.Context, db DBTX, routeID int64, kinds []string) error {
	q := dbgen.New(db)
	ids := []int64{routeID}
	routes, err := q.LockProfileRoutes(ctx, dbgen.LockProfileRoutesParams{OrgID: r.orgID, RouteIds: ids})
	if err != nil || len(routes) == 0 || !slices.Contains(kinds, routes[0].Previous) {
		return err
	}
	ours, err := q.HasProfileProjection(ctx, dbgen.HasProfileProjectionParams{OrgID: r.orgID, RouteID: routeID})
	if err != nil || ours {
		return err
	}
	_, err = r.projectCauses(ctx, db, routes, ids, routeID, r.business.Now().UTC())
	return err
}

func (r *Renderer) projectCauses(ctx context.Context, db DBTX, routes []dbgen.LockProfileRoutesRow, ids []int64, recoveredRoute int64, now time.Time) (func(context.Context), error) {
	var cleared []dbgen.LockProfileRoutesRow
	if len(ids) != 0 {
		q := dbgen.New(db)
		for _, route := range routes {
			if !slices.Contains(ids, route.ID) {
				continue
			}
			// Only our own projection may be replaced. The preceding
			// writer may own an older warning with the same diagnostic.
			if route.Previous != "" && !route.Deleted && route.ID != recoveredRoute {
				ours, err := q.HasProfileProjection(ctx, dbgen.HasProfileProjectionParams{OrgID: r.orgID, RouteID: route.ID})
				if err != nil {
					return nil, err
				}
				if !ours {
					continue
				}
			}
			kind, err := q.ProjectProfileCause(ctx, dbgen.ProjectProfileCauseParams{OrgID: r.orgID, RouteID: route.ID})
			if err != nil {
				return nil, fmt.Errorf("update profile warning: %w", err)
			}
			if kind != "" {
				if err := q.MarkProfileProjection(ctx, dbgen.MarkProfileProjectionParams{OrgID: r.orgID, RouteID: route.ID}); err != nil {
					return nil, err
				}
			}
			switch {
			case kind != "" && kind != route.Previous:
				if err := r.internal.Raise(ctx, r.q(db), now, internalalerts.TemplateError, internalalerts.Entity{ID: route.PublicID, Name: route.Name}, map[string]string{"template": kind}); err != nil {
					return nil, err
				}
			case kind == "" && route.Previous != "":
				if err := r.internal.Resolve(ctx, r.q(db), now, internalalerts.TemplateError, route.PublicID); err != nil {
					return nil, err
				}
				cleared = append(cleared, route)
			}
		}
	}
	return func(ctx context.Context) {
		for _, route := range cleared {
			r.log.Log(ctx, logging.TemplateRecovered, logging.F("route", route.PublicID), logging.F("template", route.Previous))
		}
	}, nil
}

// ExpireProfileAttempts retires causes before retention deletes a group's
// details and ultimately its pin. A retry after commit finds no old causes.
func (r *Renderer) ExpireProfileAttempts(ctx context.Context, now time.Time) error {
	for {
		var after func(context.Context)
		var work bool
		err := pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{}, func(tx pgx.Tx) error {
			if err := db.MarkWriter(ctx, tx); err != nil {
				return err
			}
			q := dbgen.New(tx)
			id, err := q.ExpiredProfileRoute(ctx, dbgen.ExpiredProfileRouteParams{OrgID: r.orgID, ClockTime: now})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			routes, err := q.LockProfileRoutes(ctx, dbgen.LockProfileRoutesParams{OrgID: r.orgID, RouteIds: []int64{id}})
			if err != nil {
				return err
			}
			expired, err := q.ExpireProfileAttempts(ctx, dbgen.ExpireProfileAttemptsParams{OrgID: r.orgID, RouteID: id, ClockTime: now})
			if err != nil {
				return err
			}
			work = len(expired) > 0
			if slices.ContainsFunc(expired, func(row dbgen.ExpireProfileAttemptsRow) bool { return row.Since.Valid }) {
				after, err = r.projectCauses(ctx, tx, routes, []int64{id}, 0, now)
			}
			return err
		})
		if err != nil || !work {
			return err
		}
		if after != nil {
			after(ctx)
		}
	}
}

// ReconcileProfileAttempts retires removed parts and transfers existing
// causes even when a move or configuration edit reaches no Destination.
// No slot ran, so this change cannot claim a successful render.
func (r *Renderer) ReconcileProfileAttempts(ctx context.Context, db DBTX, groupID, routeID int64) error {
	if r.pinned == nil {
		return nil
	}
	p, err := r.pinned(ctx, db, groupID)
	if err != nil || p == nil || !p.Tracked {
		return err
	}
	src := &Source{ID: groupID, Route: RouteRef{ID: routeID}, presentation: p}
	a, err := r.BeginProfileAttempt(ctx, db, src)
	if err != nil {
		return err
	}
	return r.QueueProfileAttempt(ctx, db, a)
}
