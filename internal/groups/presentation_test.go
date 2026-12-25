// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/routing"
)

func presentationInputs() dbgen.PresentationInputsRow {
	return dbgen.PresentationInputsRow{
		RouteID: 2, RoutePublicID: "RTDBAAAAAAAAAA", RouteRevision: 11, OrganizationRevision: 23,
		ProfileID: "MP0000000000AA", ContentRevision: 2, ProfileRevision: 3, FormatVersion: 1,
		SystemKey: pgtype.Text{String: "compact", Valid: true}, Language: "ru", TeamLabel: "team", SeverityLabel: "severity",
		TimeZone: "UTC", InstanceLabels: []string{"pod"}, GroupKey: []string{"alertname", "cluster"},
		MessageStatusStyles:    []byte(`{"firing":{"emoji":"🔥","color":"#ff0000"}}`),
		MessageLabelExclusions: []string{"skip*"}, RuleIds: []string{"KR0000000000AA"},
		TemplateRootMessage: pgtype.Text{String: "body", Valid: true}, TemplateLine: pgtype.Text{String: "line", Valid: true},
		TemplateAckTimeoutNotice: pgtype.Text{String: "notice", Valid: true},
		Document: []byte(`{"blocks":[
            {"id":"MB0000000000AA","kind":"heading"},
            {"id":"MB0000000000AB","kind":"summary"},
            {"id":"MB0000000000AC","kind":"description"},
            {"id":"MB0000000000AD","kind":"information"},
            {"id":"MB0000000000AE","kind":"labels"},
            {"id":"MB0000000000AF","kind":"alerts","settings":{"limit":5}},
            {"id":"MB0000000000AG","kind":"links","settings":{"rules":"all","placement":"beside_alert"}},
            {"id":"MB0000000000AH","kind":"service"},
            {"id":"MB0000000000AJ","kind":"buttons"}]}`),
	}
}

func TestPresentationLegacyAndProfile(t *testing.T) {
	row := presentationInputs()
	p, err := presentationOf(row, true)
	if err != nil || p.OwnLabels || p.OwnLayout || !slices.Equal(p.Labels, []string{"cluster", "team", "namespace"}) ||
		p.Styles != messageprofiles.PreviousStyles() || len(p.Exclusions) > 0 || p.Line != "line" || p.Root != "body" || p.AckTimeout != "notice" {
		t.Fatalf("previous: %+v %v", p, err)
	}
	layout := routing.DefaultMessageLayout()
	layout.Order = []string{"alerts", "text", "labels", "fields"}
	layout.AlertsListed = 3
	row.MessageLayout, _ = json.Marshal(layout)
	row.MessageLabels = []string{}
	for _, old := range []bool{true, false} {
		got, err := presentationOf(row, old)
		if err != nil || !got.OwnLayout || !got.OwnLabels || got.Labels == nil || len(got.Labels) != 0 || len(got.Channels) != 4 {
			t.Fatalf("explicit legacy fields: %+v %v", got, err)
		}
		placement := "beside_alert"
		if old {
			placement = "shared"
		}
		for ch, c := range got.Channels {
			i := slices.IndexFunc(c.Blocks, func(b messageprofiles.Block) bool { return b.Kind == "links" })
			if i < 0 || c.Blocks[i].Settings["placement"] != placement || !got.Layouts[ch].Equal(layout) ||
				c.Blocks[1].Kind != "alerts" || c.Blocks[1].Settings["limit"] != 3 || c.Thread["limit"] != 3 {
				t.Errorf("%s: %+v", ch, c)
			}
		}
	}
	row.MessageOverrides = []byte(`{"route_channels":{"bridge":{"thread":{"limit":4}}}}`)
	p, err = presentationOf(row, false)
	if err != nil || p.Styles.Firing.Emoji != "🔥" || !slices.Equal(p.Exclusions, []string{"skip*"}) || p.Channels["bridge"].Thread["limit"] != float64(4) {
		t.Fatalf("profile: %+v %v", p, err)
	}
	for _, change := range []func(*dbgen.PresentationInputsRow){
		func(r *dbgen.PresentationInputsRow) { r.Document = []byte("{") },
		func(r *dbgen.PresentationInputsRow) { r.MessageStatusStyles = []byte("{") },
		func(r *dbgen.PresentationInputsRow) { r.MessageOverrides = []byte("{") },
	} {
		bad := row
		change(&bad)
		if _, err := presentationOf(bad, false); err == nil {
			t.Fatal("accepted malformed row")
		}
	}
}

type presentationDB struct {
	start         int64
	tail          []dbgen.PresentationActivationTailRow
	extraRevision int64
	onActivate    context.CancelFunc
	backfill      bool
	groups        []int64
	saved         []dbgen.SavePresentationParams
	cursor        dbgen.CheckpointPresentationParams
	fail          string
	stop          context.CancelFunc
	calls         []string
	real          *clock.Manual
}

var errPin = errors.New("presentation write failed")

func (d *presentationDB) failure(step string) error {
	if d.fail == step {
		return errPin
	}
	return nil
}
func (d *presentationDB) StartPresentation(_ context.Context, org int64) (bool, error) {
	d.start = org
	return d.backfill, d.failure("start")
}
func (d *presentationDB) LockPresentationBatch(context.Context, int64) (int64, error) {
	if d.fail == "busy" {
		return 0, pgx.ErrNoRows
	}
	return orgID, d.failure("lock")
}
func (d *presentationDB) NextPresentationSource(context.Context, int64) (dbgen.NextPresentationSourceRow, error) {
	if d.fail == "idle" {
		return dbgen.NextPresentationSourceRow{}, pgx.ErrNoRows
	}
	return dbgen.NextPresentationSourceRow{Source: "route", SourceID: 2, Revision: 6, AfterGroupID: 4}, d.failure("source")
}
func (d *presentationDB) PresentationGroups(_ context.Context, p dbgen.PresentationGroupsParams) ([]int64, error) {
	if p.OrgID != orgID || p.Source != "route" || p.SourceID != 2 || p.AfterGroupID != 4 || p.BatchSize != PresentationBatch {
		return nil, errors.New("wrong scope")
	}
	return d.groups, d.failure("groups")
}
func (d *presentationDB) PresentationInputs(context.Context, dbgen.PresentationInputsParams) (dbgen.PresentationInputsRow, error) {
	row := presentationInputs()
	if d.fail == "resolve" {
		row.Document = nil
	}
	return row, d.failure("inputs")
}
func (d *presentationDB) SavePresentation(_ context.Context, p dbgen.SavePresentationParams) error {
	d.saved = append(d.saved, p)
	return d.failure("save")
}
func (d *presentationDB) CheckpointPresentation(_ context.Context, p dbgen.CheckpointPresentationParams) error {
	d.cursor = p
	if d.stop != nil {
		d.stop()
	}
	return d.failure("checkpoint")
}

func TestPresentationAtCreation(t *testing.T) {
	for _, fail := range []string{"", "start", "inputs", "save"} {
		h := newHarness(t)
		d := &presentationDB{fail: fail}
		h.db.presentationQueries = d
		h.svc.capturePresentations = true
		h.clock.Advance(24 * time.Hour)
		a := h.alert(2, "warning", map[string]string{"alertname": "Probe"})
		_, err := h.apply(ingest.ChangeFired, a)
		if fail != "" {
			if !errors.Is(err, errPin) {
				t.Fatalf("%s: %v", fail, err)
			}
			continue
		}
		if err != nil || d.start != orgID || len(d.saved) != 1 {
			t.Fatalf("start %+v %v", d, err)
		}
		r := d.saved[0]
		if r.Legacy || r.AlertGroupID != h.groupOf(t, a).ID || r.RouteRevision != 11 || r.ProfileRevision != 3 || r.ContentRevision != 2 || r.OrganizationRevision != 23 {
			t.Fatalf("saved %+v", r)
		}
		h.resolve(t, a)
		if len(d.saved) != 1 {
			t.Fatal("resolution rewrote presentation")
		}
	}
}

func TestPresentationCheckpoint(t *testing.T) {
	h := newHarness(t)
	d := &presentationDB{groups: []int64{5, 6}}
	h.db.presentationQueries = d
	for _, step := range []string{"busy", "idle", "lock", "source", "groups", "inputs", "resolve", "save", "checkpoint", ""} {
		d.fail, d.saved = step, nil
		work, err := h.svc.BackfillPresentations(t.Context())
		if work != (step == "") || (err == nil) != (step == "" || step == "busy" || step == "idle") {
			t.Fatalf("%s: work=%t %v", step, work, err)
		}
	}
	if len(d.saved) != 2 || !d.saved[0].Legacy || d.cursor.Revision != 6 || d.cursor.AfterGroupID != 6 || !d.cursor.Finished {
		t.Fatalf("checkpoint %+v", d.cursor)
	}
	d.groups = slices.Repeat([]int64{7}, PresentationBatch)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.stop = cancel
	h.svc.RunPresentationBackfill(ctx, nil, nil, "current")
	if d.cursor.Finished || d.cursor.AfterGroupID != 7 {
		t.Fatal(d.cursor)
	}

}

func (d *presentationDB) BeginPresentationActivation(context.Context) error {
	d.calls = append(d.calls, "begin")
	return d.failure("begin")
}

func (d *presentationDB) PresentationCandidate(_ context.Context, p dbgen.PresentationCandidateParams) (dbgen.PresentationCandidateRow, error) {
	d.calls = append(d.calls, "candidate")
	if p.OrgID != orgID || p.ReplicaID != "current" || !p.LiveSince.Equal(d.real.Now().Add(-keyring.LiveExpiry)) {
		return dbgen.PresentationCandidateRow{}, errors.New("wrong candidate")
	}
	if d.fail == "active" {
		return dbgen.PresentationCandidateRow{Phase: "active"}, nil
	}
	return dbgen.PresentationCandidateRow{Phase: "backfill", ClaimRevision: 9 + d.extraRevision, Eligible: d.fail != "draining"}, d.failure("candidate")
}

func (d *presentationDB) RetainedPresentationClaims(_ context.Context, p dbgen.RetainedPresentationClaimsParams) (dbgen.RetainedPresentationClaimsRow, error) {
	d.calls = append(d.calls, "claims")
	if p.OrgID != orgID || !p.RealNow.Equal(d.real.Now()) || !p.LiveSince.Equal(d.real.Now().Add(-keyring.LiveExpiry)) {
		return dbgen.RetainedPresentationClaimsRow{}, errors.New("wrong retained claims scan")
	}
	return dbgen.RetainedPresentationClaimsRow{Retained: []byte("{}"), Supported: d.fail != "lost"}, d.failure("claims")
}

func (d *presentationDB) RepairPresentationGap(context.Context, int64) (int64, error) {
	d.calls = append(d.calls, "repair")
	if d.fail == "gap" {
		return 1, nil
	}
	return 0, d.failure("repair")
}

func (d *presentationDB) LockPresentationActivation(context.Context, int64) (int64, error) {
	d.calls = append(d.calls, "lock")
	if d.fail == "long" {
		return 0, &pgconn.PgError{Code: "55P03"}
	}
	if d.fail == "busy" {
		return 0, pgx.ErrNoRows
	}
	if d.fail == "rewind" {
		d.real.Advance(-time.Second)
	} else {
		d.real.Advance(time.Second)
	}
	return orgID, d.failure("lock")
}

func (d *presentationDB) PresentationActivationTail(context.Context, int64) ([]dbgen.PresentationActivationTailRow, error) {
	d.calls = append(d.calls, "tail")
	return d.tail, d.failure("tail")
}

func (d *presentationDB) ActivatePresentations(_ context.Context, p dbgen.ActivatePresentationsParams) (int64, error) {
	d.calls = append(d.calls, "switch")
	if d.onActivate != nil {
		d.onActivate()
	}
	if p.OrgID != orgID || p.ReplicaID != "current" || !p.RealNow.Equal(d.real.Now()) ||
		p.ClaimRevision != 9+d.extraRevision || string(p.Retained) != "{}" || !p.LiveSince.Valid || !p.LiveSince.Time.Equal(p.RealNow.Add(-keyring.LiveExpiry)) {
		return 0, errors.New("stale activation instant")
	}
	if d.fail == "dirty" {
		return 0, nil
	}
	return 1, d.failure("switch")
}

func TestPresentationActivation(t *testing.T) {
	h := newHarness(t)
	h.clock.Advance(24 * time.Hour)
	order := []string{"begin", "candidate", "claims", "repair", "lock", "tail", "switch"}
	for _, tc := range []struct {
		step           string
		n              int
		active, failed bool
	}{
		{"begin", 1, false, true}, {"candidate", 2, false, true}, {"draining", 2, false, false}, {"active", 2, true, false},
		{"claims", 3, false, true}, {"lost", 3, false, false}, {"repair", 4, false, true}, {"gap", 4, false, false},
		{"busy", 5, false, false}, {"lock", 5, false, true}, {"long", 5, false, false},
		{"rewind", 6, false, false}, {"tail", 6, false, true},
		{"switch", 7, false, true}, {"dirty", 7, false, false}, {"", 7, true, false},
	} {
		d := &presentationDB{fail: tc.step, real: clock.NewManual(t0)}
		h.db.presentationQueries, h.svc.real = d, d.real
		got, err := h.svc.ActivatePresentations(t.Context(), "current")
		if got != tc.active || (err != nil) != tc.failed || !slices.Equal(d.calls, order[:tc.n]) {
			t.Fatalf("%s: activated %t after %v, %v", tc.step, got, d.calls, err)
		}
	}
}

// ActivationAttempts gives the external PostgreSQL tests successive passes
// of one worker with the same private scan and a controlled real clock.
func (s *Service) ActivationAttempts(replica string) func(context.Context) (bool, error) {
	var scan activationScan
	return func(ctx context.Context) (bool, error) {
		return s.activatePresentations(ctx, replica, &scan)
	}
}

func TestPresentationActivationTail(t *testing.T) {
	h := newHarness(t)
	d := &presentationDB{real: clock.NewManual(t0)}
	h.db.presentationQueries, h.svc.real = d, d.real
	group := dbgen.PresentationActivationTailRow{Source: "group", SourceID: 23, Revision: 4, Retained: true}
	var scan activationScan
	check := func(fail string, want, fresh, failed bool) {
		t.Helper()
		d.fail, d.calls = fail, nil
		got, err := h.svc.activatePresentations(t.Context(), "current", &scan)
		if got != want || (err != nil) != failed || slices.Contains(d.calls, "claims") != fresh || slices.Contains(d.calls, "repair") != fresh {
			t.Fatalf("%s: active %v, calls %v, error %v", fail, got, d.calls, err)
		}
	}
	check("gap", false, true, false)
	if scan.retained == nil || !scan.last.Equal(d.real.Now()) || scan.gapChecked {
		t.Fatal("lost the retained scan time on the first gap repair")
	}
	d.real.Advance(-2 * time.Second)
	check("long", false, true, false)
	scan.gapChecked = false
	d.calls, d.fail = nil, "gap"
	if ok, err := h.svc.activatePresentations(t.Context(), "current", &scan); err != nil || ok || !slices.Equal(d.calls, []string{"begin", "candidate", "repair"}) {
		t.Fatalf("retained leases did not prove gap coverage: %v, %v", d.calls, err)
	}
	d.calls, d.fail = nil, "long"
	if _, err := h.svc.activatePresentations(t.Context(), "current", &scan); err != nil || !scan.gapChecked || !slices.Contains(d.calls, "repair") {
		t.Fatalf("gap not checked after repair: %v %v", d.calls, err)
	}
	d.tail = slices.Repeat([]dbgen.PresentationActivationTailRow{group}, 5)
	check("", false, false, false)
	check("draining", false, false, false)
	d.tail = []dbgen.PresentationActivationTailRow{group, {Source: "organization"}}
	check("", false, false, false)
	if len(d.saved) != 0 {
		t.Fatal("large or common tail processed under lock")
	}
	d.extraRevision++
	check("", false, true, false)
	d.real.Advance(-time.Minute)
	check("", false, true, false)
	d.tail = []dbgen.PresentationActivationTailRow{group}
	check("inputs", false, false, true)
	check("checkpoint", false, true, true)
	d.tail = append(d.tail, dbgen.PresentationActivationTailRow{Source: "group", SourceID: 24, Revision: 7})
	d.saved = nil
	check("", true, true, false)
	if len(d.saved) != 1 || d.saved[0].AlertGroupID != group.SourceID || d.cursor.SourceID != 24 || !d.cursor.Finished || d.cursor.Revision != 7 {
		t.Fatalf("did not reconcile exactly the retained group and checkpoint the deletion: %+v %+v", d.saved, d.cursor)
	}
}

func TestPresentationActivationWhileBusy(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &presentationDB{real: clock.NewManual(t0), groups: []int64{7}, onActivate: cancel}
	h.db.presentationQueries, h.svc.real = d, d.real
	h.svc.RunPresentationBackfill(ctx, nil, nil, "current")
	if !slices.Contains(d.calls, "switch") || len(d.saved) != 1 {
		t.Fatalf("skipped the switch after a nonempty batch: %v", d.calls)
	}
}
