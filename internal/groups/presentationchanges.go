// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	orgdb "github.com/muster-io/muster/internal/organization/dbgen"
	"github.com/muster-io/muster/internal/routing"
	routingdb "github.com/muster-io/muster/internal/routing/dbgen"
)

// ReadPresentation is the common read for subsequent events and claimed
// work. Desired changes are visible immediately, even before their wake-up.
// No result selects the preceding renderer during a rolling upgrade.
func ReadPresentation(ctx context.Context, tx DBTX, orgID, groupID int64) (*Presentation, int64, error) {
	row, err := dbgen.New(tx).EffectivePresentation(ctx, dbgen.EffectivePresentationParams{OrgID: orgID, AlertGroupID: groupID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read the Alert Group presentation: %w", err)
	}
	p, err := decodePresentation(row.Document)
	if err != nil || row.FormatVersion != 1 || !messageprofiles.ReadableChannels(p.Channels) {
		p = &Presentation{Unreadable: true}
	}
	p.ProfileID, p.ContentRevision, p.Legacy, p.Tracked = row.ProfileID, row.ContentRevision, row.Legacy, row.Tracked
	p.Revision, p.LabelsReset = row.Revision, row.LabelsReset
	digest := sha256.Sum256(row.Document)
	p.DocumentHash = digest[:]
	return p, row.Revision, nil
}

func decodePresentation(raw []byte) (*Presentation, error) {
	var p Presentation
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("decode the Alert Group presentation: %w", err)
	}
	for _, ch := range []string{"mattermost", "slack", "telegram", "bridge"} {
		if len(p.Channels[ch].Blocks) == 0 {
			return nil, errors.New("incomplete Alert Group presentation")
		}
	}
	// Earlier pins stored the complete C-38 settings in each frozen
	// channel. Reconstruct the view from that pin, never the live Route.
	if len(p.Layouts) == 0 {
		pinLayouts(&p, routing.LegacyPresentation(nil, p.Labels, p.DisplayGroupKey, p.SeverityLabel, p.TeamLabel), nil)
	}
	return &p, nil
}

// One entry per changed field. Channel values are resolved at commit, even
// on reset. Older entries for other fields keep their original revision.
type presentationField struct {
	Revision int64 `json:"revision"`
	Reset    bool  `json:"reset"`
	Value    any   `json:"value"`
}

type presentationEdit struct {
	fields           map[string]presentationField
	edits            messageprofiles.LegacyEdits
	groupKey, labels []string
	renamed          bool
	check            messageprofiles.PinnedTemplateCheck
}

func (e *presentationEdit) put(path string, value any, reset bool) {
	e.fields[path] = presentationField{Reset: reset, Value: value}
}

func routeEdit(before, next routing.Route, changes messageprofiles.LegacyEdits) presentationEdit {
	e := presentationEdit{fields: map[string]presentationField{}, edits: changes,
		groupKey: next.GroupKey, labels: next.MessageLabels, renamed: before.Name != next.Name}
	// A new key changes the derived display list, never the key by which
	// these Alerts were grouped. Explicit labels mask this until reset.
	if !next.OwnMessageLabels && !slices.Equal(before.GroupKey, next.GroupKey) {
		e.put("/group_key", next.GroupKey, false)
	}
	for ch, edits := range changes {
		for _, change := range edits {
			path := string(change.Field)
			entry, found := e.fields[path]
			if !found {
				entry = presentationField{Reset: change.Reset, Value: map[string]any{}}
				e.fields[path] = entry
			}
			entry.Value.(map[string]any)[ch] = change.Value
		}
	}
	a, b := before.Policy, next.Policy
	if a.Language != b.Language {
		e.put("/policy/language", b.Language, false)
	}
	if !slices.Equal(a.SnoozeDurationsSeconds, b.SnoozeDurationsSeconds) {
		e.put("/policy/snooze_durations_seconds", b.SnoozeDurationsSeconds, false)
	}
	template := func(path string, old, now *string) {
		if old == nil && now == nil || old != nil && now != nil && *old == *now {
			return
		}
		value := ""
		if now != nil {
			value = *now
		}
		e.put("/policy/templates/"+path, value, now == nil)
	}
	template("root_message", a.Templates.RootMessage, b.Templates.RootMessage)
	template("line", a.Templates.Line, b.Templates.Line)
	return e
}

func organizationEdit(a, b organization.Organization) presentationEdit {
	e := presentationEdit{fields: map[string]presentationField{}}
	for path, pair := range map[string][2]string{
		"/severity_label": {a.SeverityLabel, b.SeverityLabel}, "/team_label": {a.TeamLabel, b.TeamLabel},
		"/time_zone": {a.TimeZone, b.TimeZone}, "/workday_start": {a.WorkdayStart, b.WorkdayStart},
		"/week_start": {a.WeekStart, b.WeekStart},
	} {
		if pair[0] != pair[1] {
			e.put(path, pair[1], false)
		}
	}
	if !slices.Equal(a.InstanceLabels, b.InstanceLabels) {
		e.put("/instance_labels", b.InstanceLabels, false)
	}
	return e
}

func (e presentationEdit) apply(p *Presentation, key []string) error {
	recompute := false
	for path, f := range e.fields {
		switch path {
		case "/policy/templates/root_message":
			p.Root = f.Value.(string)
		case "/policy/templates/line":
			p.Line = f.Value.(string)
		case "/policy/language":
			p.Language = f.Value.(string)
		case "/policy/snooze_durations_seconds":
			p.SnoozeDurations = f.Value.([]int64)
		case "/severity_label":
			p.SeverityLabel, recompute = f.Value.(string), true
		case "/team_label":
			p.TeamLabel, recompute = f.Value.(string), true
		case "/time_zone":
			p.TimeZone = f.Value.(string)
		case "/workday_start":
			p.WorkdayStart = f.Value.(string)
		case "/week_start":
			p.WeekStart = f.Value.(string)
		case "/instance_labels":
			p.InstanceLabels = f.Value.([]string)
		case "/group_key":
			p.DisplayGroupKey, recompute = e.groupKey, true
		case "/message_labels":
			// Explicit channel choices stay in their own blocks. The
			// fallback is the Route list, never another channel's choice.
			p.OwnLabels, p.Labels, p.DisplayGroupKey = !f.Reset, e.labels, e.groupKey
			recompute = recompute || f.Reset
		default:
			if strings.HasPrefix(path, "/message_layout/") {
				p.OwnLayout = !f.Reset
			}
		}
	}
	if recompute && !p.OwnLabels {
		if p.DisplayGroupKey != nil {
			key = p.DisplayGroupKey
		}
		p.Labels = routing.MessageLabels(nil, key, p.SeverityLabel, p.TeamLabel)
	}
	if p.Layouts == nil {
		p.Layouts = map[string]routing.MessageLayout{}
	}
	for _, ch := range []string{"mattermost", "slack", "telegram", "bridge"} {
		c := p.Channels[ch]
		if len(e.edits[ch]) == 0 {
			continue
		}
		if err := c.ApplyPinned(e.edits[ch], e.check); err != nil {
			return err
		}
		p.Channels[ch] = c
		layout, ok := p.Layouts[ch]
		if !ok {
			layout = routing.DefaultMessageLayout()
		}
		p.Layouts[ch] = layout.WithLegacy(e.edits[ch])
	}
	return nil
}

// Only an argument whose meaning changed needs a new signed action.
// A previously removed argument can never silently acquire its old ID
// when it returns. Calendar changes leave duration buttons alone.
func reviseSnoozeButtons(p *Presentation, old Presentation, revision int64) {
	if revision <= 0 {
		return
	}
	buttonRevision := uint64(revision)
	mark := func(index int) {
		if p.SnoozeButtonRevisions == nil {
			p.SnoozeButtonRevisions = make(map[int]uint64)
		}
		p.SnoozeButtonRevisions[index] = buttonRevision
	}
	for i := range min(len(p.SnoozeDurations), buttons.MaxSnoozeDurations) {
		if i >= len(old.SnoozeDurations) || old.SnoozeDurations[i] != p.SnoozeDurations[i] {
			mark(i)
		}
	}
	if len(p.SnoozeDurations) == 0 {
		return
	}
	if len(old.SnoozeDurations) == 0 || p.TimeZone != old.TimeZone || p.WorkdayStart != old.WorkdayStart {
		mark(buttons.ArgumentTomorrow)
		mark(buttons.ArgumentWeekStart)
	} else if p.WeekStart != old.WeekStart {
		mark(buttons.ArgumentWeekStart)
	}
}

// SaveRoutePresentation runs with the Route already locked. Profile and
// assignment-only edits never enter the group walk.
func (s *Service) SaveRoutePresentation(ctx context.Context, tx routingdb.DBTX, before, next routing.Route, check messageprofiles.PinnedTemplateCheck) (bool, error) {
	changes, err := next.LegacyEdits()
	if err != nil {
		return false, err
	}
	edit := routeEdit(before, next, changes)
	edit.check = check
	if len(edit.fields) == 0 {
		// A rename alone still uses the ordinary Route walk. When a
		// change is captured, its recipients already see the new name.
		return before.Name == next.Name, nil
	}
	kind := KindRouteMessageSettings
	_, key := edit.fields["/group_key"]
	if _, labels := edit.fields["/message_labels"]; labels || key || edit.renamed {
		kind = KindRouteMessageLabels
	}
	return s.captureEdit(ctx, dbgen.New(tx), before.ID, kind, edit)
}

// SaveOrganizationPresentation orders a settings save with every Route's
// creation, Reopen, Unresolve and move. No profile defaults enter this edit.
func (s *Service) SaveOrganizationPresentation(ctx context.Context, tx orgdb.DBTX, before, next organization.Organization) (bool, error) {
	q := dbgen.New(tx)
	if err := q.LockPresentationRoutes(ctx, s.orgID); err != nil {
		return false, err
	}
	return s.captureEdit(ctx, q, 0, KindOrganizationMessageSettings, organizationEdit(before, next))
}

type presentationWakeups interface {
	WakePresentationRoute(context.Context, dbgen.WakePresentationRouteParams) error
	NotifyPresentationWork(context.Context) error
}

type presentationSaves interface {
	presentationWakeups
	StartPresentation(context.Context, int64) (bool, error)
	LockPresentationWork(context.Context, int64) (int64, error)
	PresentationRecipients(context.Context, dbgen.PresentationRecipientsParams) ([]dbgen.PresentationRecipientsRow, error)
	RememberDisplayGroupKey(context.Context, dbgen.RememberDisplayGroupKeyParams) (int64, error)
	SavePresentationChange(context.Context, dbgen.SavePresentationChangeParams) (int64, error)
}

func (s *Service) captureEdit(ctx context.Context, q presentationSaves, routeID int64, kind string, edit presentationEdit) (bool, error) {
	backfill, err := q.StartPresentation(ctx, s.orgID)
	if err != nil || backfill {
		return false, err
	}
	if _, err := q.LockPresentationWork(ctx, s.orgID); err != nil {
		return false, err
	}
	rows, err := q.PresentationRecipients(ctx, dbgen.PresentationRecipientsParams{OrgID: s.orgID, RouteID: routeID})
	if err != nil {
		return false, err
	}
	work := map[int64]bool{}
	for _, row := range rows {
		p, err := decodePresentation(row.Document)
		if err != nil {
			return false, err
		}
		old := *p
		if err := edit.apply(p, row.GroupKeyLabels); err != nil {
			return false, err
		}
		revision := row.Revision + 1
		reviseSnoozeButtons(p, old, revision)
		doc, err := json.Marshal(p)
		if err != nil {
			return false, err
		}
		// A newly included Severity label can be invisible under this
		// recipient's own settings, yet matter after a later label change.
		if _, key := edit.fields["/group_key"]; key && len(edit.fields) == 1 && !edit.renamed && slices.Equal(old.Labels, p.Labels) {
			n, err := q.RememberDisplayGroupKey(ctx, dbgen.RememberDisplayGroupKeyParams{OrgID: s.orgID, AlertGroupID: row.ID,
				WorkRouteID: row.RouteID, Revision: row.Revision, Document: doc})
			if err != nil {
				return false, err
			}
			if n != 1 {
				return false, errors.New("concurrent Alert Group display key update")
			}
			continue
		}
		for key, field := range edit.fields {
			field.Revision = revision
			if key == "/message_labels" && field.Reset {
				// A recipient may have been closed during a Team or Severity
				// label edit. Record exactly what its channels will display.
				values := make(map[string][]string, len(p.Channels))
				for name, channel := range p.Channels {
					values[name] = channel.LegacyLabels(p.Labels)
				}
				field.Value = values
			}
			edit.fields[key] = field
		}
		fields, err := json.Marshal(edit.fields)
		if err != nil {
			return false, err
		}
		n, err := q.SavePresentationChange(ctx, dbgen.SavePresentationChangeParams{OrgID: s.orgID, AlertGroupID: row.ID,
			WorkRouteID: row.RouteID, Revision: revision, Fields: fields, Document: doc})
		if err != nil {
			return false, err
		}
		if n != 1 {
			return false, errors.New("concurrent Alert Group presentation revision")
		}
		work[row.RouteID] = true
	}
	for route := range work {
		if err := s.wakePresentation(ctx, q, route, kind); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (s *Service) wakePresentation(ctx context.Context, q presentationWakeups, routeID int64, kind string) error {
	if err := q.WakePresentationRoute(ctx, dbgen.WakePresentationRouteParams{
		OrgID: s.orgID, RouteID: routeID, Kind: kind, RequestedAt: s.clock.Now().UTC(),
	}); err != nil {
		return err
	}
	return q.NotifyPresentationWork(ctx)
}

type presentationProgress interface {
	PendingPresentationChanges(context.Context, dbgen.PendingPresentationChangesParams) ([]dbgen.PendingPresentationChangesRow, error)
	FinishPresentationChange(context.Context, dbgen.FinishPresentationChangeParams) (int64, error)
}

// presentationBatch never uses the Route's current recipient list or the
// cursor of a previous batch. A later save can dirty even a lower group ID.
// The group locks cover reading the current lifecycle state, rendering it
// through the dispatcher and comparing the revision before acknowledging.
func (s *Service) presentationBatch(ctx context.Context, q Queries, work presentationProgress, l db.Lease, row dbgen.LockOpenGroupUpdateRow, limit int, after *committed) (batchOutcome, error) {
	rows, err := work.PendingPresentationChanges(ctx, dbgen.PendingPresentationChangesParams{
		OrgID: s.orgID, RouteID: row.RouteID.Int64, Lim: int32(limit), //nolint:gosec // G115: the worker's bounded batch size
	})
	if err != nil {
		return batchOutcome{}, err
	}
	done := len(rows) < limit
	render := s.rerender
	// A Route wake-up or a transfer can also carry a pending Team label.
	// Classify only its recipients and render in the same transaction.
	// A group that was closed during the save can share the wake-up after
	// Reopen. Leave its independent revision for the next batch.
	if slices.ContainsFunc(rows, func(r dbgen.PendingPresentationChangesRow) bool { return r.EvaluateTeams }) {
		before := len(rows)
		rows = slices.DeleteFunc(rows, func(r dbgen.PendingPresentationChangesRow) bool { return !r.EvaluateTeams })
		done = done && len(rows) == before
		render = s.evaluateAndRerender
	}
	ids := make([]int64, len(rows))
	for i, next := range rows {
		ids[i] = next.AlertGroupID
	}
	changed, err := render(ctx, q, ids, after)
	if err != nil {
		return batchOutcome{}, err
	}
	for _, next := range rows {
		n, err := work.FinishPresentationChange(ctx, dbgen.FinishPresentationChangeParams{
			OrgID: s.orgID, RouteID: row.RouteID.Int64, AlertGroupID: next.AlertGroupID, Revision: next.DesiredRevision,
		})
		if err != nil {
			return batchOutcome{}, err
		}
		if n != 1 {
			return batchOutcome{}, errors.New("lost Alert Group presentation revision")
		}
	}
	out := batchOutcome{changed: changed, done: done}
	if out.done {
		err = q.DeleteOpenGroupUpdate(ctx, dbgen.DeleteOpenGroupUpdateParams{OrgID: s.orgID, ID: row.ID})
	} else {
		err = q.AdvanceOpenGroupUpdate(ctx, dbgen.AdvanceOpenGroupUpdateParams{
			OrgID: s.orgID, ID: row.ID, AfterAlertGroupID: ids[len(ids)-1], LeaseUntil: l.Clocks.Real.Now().UTC().Add(l.Duration),
		})
	}
	return out, err
}
