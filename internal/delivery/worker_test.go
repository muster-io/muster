// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/groups"
	idb "github.com/muster-io/muster/internal/internalalerts/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/telegram"
)

const orgID = 1

var (
	business0 = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	real0     = time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)
	errBoom   = errors.New("boom")
	// infinity stands for next_attempt_at = 'infinity' in the fake: the due time of a delivery a Maintenance window
	// holds, after every other.
	infinity = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
)

// The tables of the fake database.
type (
	fakeDest struct {
		id                        int64
		publicID                  string
		name, typ                 string
		connection                *int64
		health                    string
		limit, per                int64
		deleted                   bool
		brokenSince, nextProbe    *time.Time
		brokenCause, brokenReason *string
		// probeOnNext is next_probe_at 'infinity': the next due delivery is the probe.
		probeOnNext bool
		// secrets are the encrypted secret columns that are set, and named its destination_secrets rows.
		secrets, named int
		// channel is the Mattermost channel.
		channel string
		// mode is the mode of an outgoing webhook, empty for none.
		mode string
		// tgChannel and tgGroup are the channel and the discussion group of a Telegram Destination, nil until known.
		tgChannel, tgGroup *int64
		// templateError is the template error of an outgoing webhook, nil for none; noReplies an outgoing webhook
		// without "reply in thread".
		templateError *string
		noReplies     bool
		// buttons is its own button set as destinations.buttons stores it, nil for "As in the Organization".
		buttons []byte
	}
	fakeRoute struct {
		language  string
		window    int64
		publicID  string
		name      string
		threshold int64
		snooze    []int64
		// toTeams is "Also to the Teams from the label" (C-26.FR-2).
		toTeams bool
		// unlisted are the Loud events the Route does not list (route.loud_events, C-36.FR-1): none by default, all
		// seven Loud as on a Route of the Paging profile.
		unlisted []string
	}
	fakeGroup struct {
		id         int64
		publicID   string
		number     int64
		title      string
		status     string
		urgent     bool
		route      int64
		created    time.Time
		resolvedAt *time.Time
		// published is set once its first Publication was marked (first_published_at); teams are its Teams, and
		// severity its Severity level, warning when empty.
		published bool
		teams     []int64
		severity  string
		// createdLoudness is the loudness its created entry was recorded with, empty for none (GetCreatedLoudness).
		createdLoudness string
		// keptBack is alert_groups.kept_back, and maintenanceUntil the end GetMaintenanceUntil reads, zero for none;
		// createdKeptBack is alert_groups.created_kept_back, set by a creation kept back and never cleared.
		keptBack         bool
		maintenanceUntil time.Time
		createdKeptBack  bool
		// attached is whether it is attached to a main Alert Group (alert_groups.attached_to_id, C-37.FR-1).
		attached bool
	}
	fakeDelivery struct {
		id, dest, group                     int64
		state                               string
		urgent                              bool
		version                             int64
		text, buttonKeyID                   string
		payload, hash                       []byte
		receivedAt                          *time.Time
		loud                                pgtype.Bool
		byConfiguration                     bool
		actualVersion                       int64
		actualHash                          []byte
		messageID, messageURL               *string
		tgPostChannel, tgThreadGroup        int64
		publishedAt, lastDelivered, started *time.Time
		publications, attempts              int64
		batchUntil                          *time.Time
		next                                time.Time
		owner                               string
		until                               time.Time
		errorClass, lastError               *string
		threadState                         string
		possibleDuplicate                   bool
		updated                             time.Time
		anchorID, chainLastID               *string
		firstFailed                         *time.Time
		lateNote, republished               bool
		// heldBy is held_by_storm_id and storm the storm_id of a Storm summary, 0 for none.
		heldBy, storm int64
		desiredRetire bool
		// responseValues are the values an outgoing webhook extracted, and threadOpened that "open thread" ran.
		responseValues map[string]string
		threadOpened   bool
		// actualKey is actual_button_key_id: the key that signed the buttons of the message sent, empty for none.
		actualKey *string
		// actualStatus is the status the Root message shows, nil when unknown; pastEditWindow says that it is past its
		// bridge's edit window, restarted is the start of a republication past it, superseded are the ids of the
		// older Root messages a republication replaced and supersededKeys the keys that signed their buttons.
		actualStatus   *string
		pastEditWindow bool
		restarted      *time.Time
		superseded     []string
		supersededKeys []string
		// entries are the entries that reached the delivery, as deliveries.entries stores them.
		entries []byte
		// configOnly is configuration_only: the pending work is an edit that a change of configuration alone made.
		configOnly bool
		// heldMaintenance is held_by_maintenance: Maintenance windows hold its Publication (C-34.FR-11).
		heldMaintenance bool
		// publishedAfter is published_after_maintenance_at, the mark of a first Publication at a release, and
		// withheldReason withheld_reason (C-34.FR-17, FR-18).
		publishedAfter pgtype.Timestamptz
		withheldReason *string
	}
	fakeReply struct {
		data                      []byte
		id, delivery, group, dest int64
		event                     string
		seqs                      []int64
		loudness                  string
		mentions, fingerprints    []string
		state                     string
		next                      time.Time
		owner                     string
		until                     time.Time
		errorClass, lastError     *string
		sentAt                    *time.Time
		messageID, buttonKeyID    *string
		created                   time.Time
		attempts                  int64
		firstFailed               *time.Time
		// page is the Page of the reply of a paged, pagedUsers the people it mentions and pageSource its source.
		page       int64
		pagedUsers []int64
		pageSource string
	}
	fakeBucket struct {
		tokens   float64
		refilled time.Time
	}
	bucketKey struct {
		kind string
		id   int64
	}
)

// fakeDB is the database of the package in memory, with the semantics of its queries: due on the business clock,
// leased on the real clock, the token buckets of the limiters and the head-of-line order of Thread replies.
type fakeDB struct {
	*directQueue
	mu sync.Mutex
	// orgButtons is the Organization's button set as organizations.buttons stores it, nil for every button.
	orgButtons []byte
	stormStyle []byte
	dests      map[int64]*fakeDest
	routes     map[int64]fakeRoute
	routeDests map[int64][]int64
	groups     map[int64]*fakeGroup
	deliveries []*fakeDelivery
	replies    []*fakeReply
	buckets    map[bucketKey]*fakeBucket
	events     []dbgen.InsertDeliveryEventParams
	notified   int
	nextID     int64
	fail       map[string]error
	calls      map[string]int
	// callOrder are the queries in the order they ran.
	callOrder []string
	// claims are the claims of due deliveries, in order: the query and the rank, as "ClaimDueDeliveries false true".
	claims  []string
	details int64
	// before runs once, before a query of that name, for changes that race the worker.
	before map[string]func()
	// connLimits are the limiters of Connections, limit and per_seconds; connLimit per connPer otherwise.
	connLimits map[int64][2]int64
	// internal are the synthetic Snapshots of Internal alerts, and hints the live-update hints.
	internal []fakeInternal
	hints    []db.Hint
	// storms are the Storms, timers the deadlines of their calm checks, timersNotified the wakes of the timer workers,
	// and connDeleted the Connections whose deletion abandoned deliveries.
	storms         map[int64]*fakeStorm
	timers         map[int64]time.Time
	timersNotified int
	// membershipLocks are the Routes whose membership lock Enqueue took shared, in order, and teamLocks the Teams'.
	membershipLocks []int64
	teamLocks       []int64
	// webhookEvents are the events of outgoing webhooks, webhookReach the pairs of Alert Group and Destination
	// recorded by retention or a membership change, and system the system entries delivery recorded.
	webhookEvents []*fakeEvent
	webhookReach  map[[2]int64]bool
	system        []groups.SystemEntry
	// copies is the Telegram copy buffer, and postLocks the posts whose copy lock was taken, in order.
	copies    map[copyKey]*fakeCopy
	postLocks []copyKey
	// busyConns are the Connections whose update lock a press holds, and updateLocks the Connections whose update lock
	// the worker tried, in order.
	busyConns   map[int64]bool
	updateLocks []int64
	// replyLocks are the rows the transactions of Thread replies locked, in order: "delivery" for LockReplyDelivery,
	// "reply" for RenewReplyLease, "sent" for RecordReplySent.
	replyLocks []string
	// The reach (enqueue_test.go): the Severity conditions of the Route Destinations by Route and Destination, any when
	// missing, the Destinations of each Team and the Teams by id.
	conditions map[int64]map[int64]string
	teamDests  map[int64][]routing.Entry
	teamChecks map[[2]int64]bool // webhook_reach_checked by Team and Destination, NULL when absent
	teamRefs   map[int64]dbgen.ListEntryTeamsRow
	// pageDB are the Pages by Mention (pages_test.go).
	pageDB fakePageDB
}

// sqlBool is a boolean of SQL — true, false or NULL — with its three-valued logic, so that the fake meets a NULL where
// a query does: a NULL from a nullable column in a boolean written to a NOT NULL column fails the statement.
type sqlBool struct{ v, null bool }

func sqlIs(b bool) sqlBool { return sqlBool{v: b} }

// sqlIn is s IN (values): NULL when s is NULL.
func sqlIn(s *string, values ...string) sqlBool {
	if s == nil {
		return sqlBool{null: true}
	}
	return sqlIs(slices.Contains(values, *s))
}

func (a sqlBool) and(b sqlBool) sqlBool {
	switch {
	case (!a.null && !a.v) || (!b.null && !b.v):
		return sqlIs(false)
	case a.null || b.null:
		return sqlBool{null: true}
	}
	return sqlIs(true)
}

func (a sqlBool) or(b sqlBool) sqlBool {
	switch {
	case (!a.null && a.v) || (!b.null && b.v):
		return sqlIs(true)
	case a.null || b.null:
		return sqlBool{null: true}
	}
	return sqlIs(false)
}

func (a sqlBool) coalesce(d bool) sqlBool {
	if a.null {
		return sqlIs(d)
	}
	return a
}

func (a sqlBool) isTrue() bool { return !a.null && a.v }

// notNull is the value of a NOT NULL column, or the error PostgreSQL gives for a NULL.
func notNull(column string, b sqlBool) (bool, error) {
	if b.null {
		return false, fmt.Errorf("null value in column %q of relation \"deliveries\" violates not-null constraint", column)
	}
	return b.v, nil
}

// fakeStorm is a row of storms.
type fakeStorm struct {
	id, route                    int64
	started                      time.Time
	calmSince, ended             *time.Time
	alertGroupCount, urgentCount int64
	// members are the Alert Groups the Storm counts, as storm_alert_groups records them.
	members []int64
}

// fakeInternal is a raise or a resolve of an Internal alert.
type fakeInternal struct {
	status, name string
	labels       map[string]string
}

func newFakeDB() *fakeDB {
	return &fakeDB{dests: map[int64]*fakeDest{}, routes: map[int64]fakeRoute{}, routeDests: map[int64][]int64{},
		groups: map[int64]*fakeGroup{}, buckets: map[bucketKey]*fakeBucket{}, fail: map[string]error{},
		calls: map[string]int{}, before: map[string]func(){}, details: 90, nextID: 100,
		connLimits: map[int64][2]int64{}, storms: map[int64]*fakeStorm{}, timers: map[int64]time.Time{},
		copies: map[copyKey]*fakeCopy{}}
}

func (f *fakeDB) call(name string) error {
	f.calls[name]++
	f.callOrder = append(f.callOrder, name)
	if b := f.before[name]; b != nil {
		delete(f.before, name)
		f.mu.Unlock()
		b()
		f.mu.Lock()
	}
	return f.fail[name]
}

func (f *fakeDB) id() int64 {
	f.nextID++
	return f.nextID
}

func (f *fakeDB) delivery(id int64) *fakeDelivery {
	for _, d := range f.deliveries {
		if d.id == id {
			return d
		}
	}
	return nil
}

func (f *fakeDB) reply(id int64) *fakeReply {
	for _, r := range f.replies {
		if r.id == id {
			return r
		}
	}
	return nil
}

func tz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func txt(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func strOf(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func at(t time.Time) *time.Time { return &t }

func nullInt(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func (f *fakeDB) ListRouteDestinations(_ context.Context, arg dbgen.ListRouteDestinationsParams) (
	[]dbgen.ListRouteDestinationsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListRouteDestinations"); err != nil {
		return nil, err
	}
	var out []dbgen.ListRouteDestinationsRow
	for _, id := range f.routeDests[arg.RouteID] {
		if d := f.dests[id]; d != nil && !d.deleted {
			out = append(out, dbgen.ListRouteDestinationsRow{ID: d.id, PublicID: d.publicID, Name: d.name,
				Type: d.typ, ConnectionID: nullInt(d.connection), Health: d.health,
				WebhookMode:    pgtype.Text{String: d.mode, Valid: d.mode != ""},
				WebhookReplies: d.typ == delivery.TypeWebhook && !d.noReplies, Buttons: d.buttons,
				OrganizationButtons: f.orgButtons, SeverityCondition: cmp.Or(f.conditions[arg.RouteID][id], "any")})
		}
	}
	slices.SortFunc(out, func(a, b dbgen.ListRouteDestinationsRow) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (f *fakeDB) GetRouteDelivery(_ context.Context, arg dbgen.GetRouteDeliveryParams) (dbgen.GetRouteDeliveryRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetRouteDelivery"); err != nil {
		return dbgen.GetRouteDeliveryRow{}, err
	}
	r, ok := f.routes[arg.ID]
	if !ok {
		return dbgen.GetRouteDeliveryRow{}, pgx.ErrNoRows
	}
	return dbgen.GetRouteDeliveryRow{PublicID: r.publicID, Name: r.name, Language: r.language,
		ThreadBatchingWindowSeconds: r.window, StormThreshold: r.threshold, DeliverToTeams: r.toTeams,
		LoudEvents: r.loudEvents()}, nil
}

// loudEvents are the Loud events the Route lists: the seven of mentions.Events but those it leaves unlisted.
func (r fakeRoute) loudEvents() []string {
	return slices.DeleteFunc(slices.Clone(mentions.Events), func(e string) bool { return slices.Contains(r.unlisted, e) })
}

func (f *fakeDB) ShareRouteMembership(_ context.Context, arg dbgen.ShareRouteMembershipParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if arg.LockClass != db.RouteMembershipLockClass {
		return errors.New("not the membership lock")
	}
	f.membershipLocks = append(f.membershipLocks, arg.RouteID)
	return f.call("ShareRouteMembership")
}

func (f *fakeDB) ShareTeamMembership(_ context.Context, arg dbgen.ShareTeamMembershipParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if arg.LockClass != db.TeamMembershipLockClass {
		return errors.New("not the team membership lock")
	}
	f.teamLocks = append(f.teamLocks, arg.TeamID)
	return f.call("ShareTeamMembership")
}

func (f *fakeDB) EnsureDelivery(_ context.Context, arg dbgen.EnsureDeliveryParams) (dbgen.EnsureDeliveryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("EnsureDelivery"); err != nil {
		return dbgen.EnsureDeliveryRow{}, err
	}
	if arg.Entries == nil {
		return dbgen.EnsureDeliveryRow{}, errors.New(`null value in column "entries"`)
	}
	for _, d := range f.deliveries {
		if d.group == arg.AlertGroupID.Int64 && d.dest == arg.DestinationID {
			entries, err := appendEntries(d.entries, arg.Entries)
			if err != nil {
				return dbgen.EnsureDeliveryRow{}, err
			}
			d.entries = entries
			return dbgen.EnsureDeliveryRow{ID: d.id, DesiredVersion: d.version, DesiredHash: d.hash,
				ThreadBatchUntil: tz(d.batchUntil), State: d.state, HeldByStormID: heldOf(d),
				Unpublished: d.publishedAt == nil, LateNote: d.lateNote}, nil
		}
	}
	d := &fakeDelivery{id: f.id(), dest: arg.DestinationID, group: arg.AlertGroupID.Int64, state: "pending",
		urgent: arg.Urgent, loud: arg.PublicationLoud, next: arg.Now, threadState: "none", updated: arg.Now,
		heldBy: arg.HeldByStormID.Int64, entries: arg.Entries, heldMaintenance: arg.HeldByMaintenance,
		publishedAfter: arg.PublishedAfterMaintenanceAt}
	if d.heldMaintenance {
		d.next = infinity
	}
	f.deliveries = append(f.deliveries, d)
	return dbgen.EnsureDeliveryRow{ID: d.id, State: d.state, HeldByStormID: heldOf(d), Inserted: true,
		Unpublished: true}, nil
}

// heldOf is held_by_storm_id of a delivery.
func heldOf(d *fakeDelivery) pgtype.Int8 {
	if d.heldBy == 0 {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: d.heldBy, Valid: true}
}

func (f *fakeDB) SetDesired(_ context.Context, arg dbgen.SetDesiredParams) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetDesired"); err != nil {
		return "", err
	}
	d := f.delivery(arg.ID)
	d.version++
	d.text, d.payload, d.hash, d.buttonKeyID = arg.DesiredText, arg.DesiredPayload, arg.DesiredHash,
		arg.ButtonKeyID.String
	if d.receivedAt == nil && arg.ReceivedAt.Valid {
		d.receivedAt = at(arg.ReceivedAt.Time)
	}
	d.byConfiguration = d.byConfiguration && arg.Quiet
	switch {
	case arg.Quiet && d.state == "not_delivered" && d.publishedAt == nil:
		d.loud = pgtype.Bool{Bool: false, Valid: true}
	case arg.Open && (d.state == "withheld" || (d.lateNote && d.publishedAt == nil)):
		d.loud = pgtype.Bool{Bool: arg.Firing, Valid: true}
	}
	if arg.Open {
		d.lateNote = false
	}
	if arg.Open && d.state == "withheld" {
		d.attempts, d.firstFailed, d.errorClass, d.lastError = 0, nil, nil, nil
	}
	d.configOnly = arg.ConfigurationOnly && d.publishedAt != nil && !d.desiredRetire &&
		(d.state == "delivered" || (d.state == "pending" && d.configOnly))
	// A delivery left pending and held by a Maintenance window waits at infinity.
	next := arg.Now
	switch {
	case d.state == "withheld" && arg.Open:
		d.heldMaintenance = arg.KeptBack && d.publishedAt == nil
		if d.heldMaintenance {
			next = infinity
		}
	case d.state == "withheld" || d.state == "deleted_in_messenger" || d.state == "retired":
	default:
		d.heldMaintenance = d.heldMaintenance || (arg.KeptBack && d.publishedAt == nil)
		if d.heldMaintenance {
			next = infinity
		}
	}
	switch {
	case d.state == "deleted_in_messenger" || d.state == "retired":
	case d.state == "withheld" && !arg.Open:
	default:
		d.state = "pending"
	}
	if d.state != "withheld" {
		d.withheldReason = nil
	}
	d.urgent, d.next, d.updated = arg.Urgent, next, arg.Now
	return d.state, nil
}

// ReleaseMaintenance releases every delivery of the Alert Group as the query does: the holds of windows end, a held
// delivery is due now, a delivery never published and never started of a resolved Alert Group is withheld with the
// reason, and one never published of an open Alert Group never published before is its first Publication, Loud as
// the release, held by the Storm given, marked (C-34.FR-17, FR-18).
func (f *fakeDB) ReleaseMaintenance(_ context.Context, arg dbgen.ReleaseMaintenanceParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ReleaseMaintenance"); err != nil {
		return err
	}
	for _, d := range f.deliveries {
		if d.group != arg.AlertGroupID || d.storm != 0 {
			continue
		}
		unpublished := (d.state == "pending" || d.state == "not_delivered") && d.publishedAt == nil
		publish := arg.Publish && !arg.Resolved && unpublished && d.started == nil
		if d.heldMaintenance || publish {
			d.receivedAt = nil
			if arg.ReceivedAt.Valid {
				d.receivedAt = at(arg.ReceivedAt.Time)
			}
		}
		switch {
		case arg.Resolved && unpublished && d.started == nil:
			reason := delivery.WithheldResolved
			d.state, d.withheldReason, d.heldBy = "withheld", &reason, 0
		case publish:
			d.heldBy = arg.HeldByStormID.Int64
			d.loud = pgtype.Bool{Bool: arg.Loud, Valid: true}
			d.byConfiguration = false
			d.publishedAfter = arg.PublishedAfter
		}
		if d.heldMaintenance {
			d.next = arg.Now
		}
		d.heldMaintenance, d.updated = false, arg.Now
	}
	return nil
}

func (f *fakeDB) GetDesiredMessage(_ context.Context, arg dbgen.GetDesiredMessageParams) (
	dbgen.GetDesiredMessageRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetDesiredMessage"); err != nil {
		return dbgen.GetDesiredMessageRow{}, err
	}
	d := f.delivery(arg.ID)
	ds := f.dests[d.dest]
	return dbgen.GetDesiredMessageRow{DesiredPayload: d.payload,
		Shown:           d.publishedAt != nil || (d.started != nil && d.state == "pending"),
		DestinationType: ds.typ, ConnectionID: nullInt(ds.connection)}, nil
}

func (f *fakeDB) RefreshDesiredMessage(_ context.Context, arg dbgen.RefreshDesiredMessageParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RefreshDesiredMessage"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); bytes.Equal(d.hash, arg.DesiredHash) {
		d.text, d.payload = arg.DesiredText, arg.DesiredPayload
	}
	return nil
}

func (f *fakeDB) SetDeliveryUrgent(_ context.Context, arg dbgen.SetDeliveryUrgentParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetDeliveryUrgent"); err != nil {
		return err
	}
	f.delivery(arg.ID).urgent = arg.Urgent
	return nil
}

func (f *fakeDB) SetThreadBatchUntil(_ context.Context, arg dbgen.SetThreadBatchUntilParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetThreadBatchUntil"); err != nil {
		return err
	}
	f.delivery(arg.ID).batchUntil = at(arg.Until)
	return nil
}

func (f *fakeDB) InsertThreadReply(_ context.Context, arg dbgen.InsertThreadReplyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertThreadReply"); err != nil {
		return err
	}
	f.replies = append(f.replies, &fakeReply{id: f.id(), delivery: arg.DeliveryID, group: arg.AlertGroupID,
		dest: arg.DestinationID, event: arg.Event, seqs: arg.EventSeqs, data: arg.EventData, loudness: arg.Loudness, mentions: arg.Mentions,
		fingerprints: arg.Fingerprints, state: arg.State, next: arg.Due, created: arg.Now, page: arg.PageID.Int64,
		pagedUsers: arg.PagedUserIds, pageSource: arg.PageSource.String})
	return nil
}

func (f *fakeDB) CollectAlerts(_ context.Context, arg dbgen.CollectAlertsParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CollectAlerts"); err != nil {
		return false, err
	}
	for _, r := range f.replies {
		if r.delivery == arg.DeliveryID && r.state == "collecting" {
			r.seqs = append(r.seqs, arg.EventSeqs...)
			if arg.EventData != nil {
				data := map[string]json.RawMessage{}
				if len(r.data) > 0 {
					if err := json.Unmarshal(r.data, &data); err != nil {
						return false, err
					}
				}
				if err := json.Unmarshal(arg.EventData, &data); err != nil {
					return false, err
				}
				r.data, _ = json.Marshal(data)
			}
			for _, fp := range arg.Fingerprints {
				if !slices.Contains(r.fingerprints, fp) {
					r.fingerprints = append(r.fingerprints, fp)
				}
			}
			switch arg.Loudness {
			case r.loudness:
				r.mentions = slices.Compact(slices.Sorted(slices.Values(append(r.mentions, arg.Mentions...))))
			case "loud":
				r.mentions = arg.Mentions
			}
			if arg.Loudness == "loud" {
				r.loudness = "loud"
			}
			return false, nil
		}
	}
	f.replies = append(f.replies, &fakeReply{id: f.id(), delivery: arg.DeliveryID, group: arg.AlertGroupID,
		dest: arg.DestinationID, event: "alerts_added", seqs: arg.EventSeqs, data: arg.EventData, loudness: arg.Loudness,
		mentions: arg.Mentions, fingerprints: arg.Fingerprints, state: "collecting", next: arg.Due, created: arg.Now})
	return true, nil
}

func (f *fakeDB) NotifyDelivery(_ context.Context, channel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch channel {
	case delivery.Channel:
		f.notified++
	case groups.TimersChannel:
		f.timersNotified++
	default:
		return errors.New("wrong channel")
	}
	return f.call("NotifyDelivery")
}

func (f *fakeDB) healthy(dest int64) bool {
	d := f.dests[dest]
	return d != nil && d.health == "healthy"
}

// work says whether a pending delivery is work for the worker: neither a Storm nor a Maintenance window holds it, and
// its Destination is not deleted unless it is its final edit.
func (f *fakeDB) work(d *fakeDelivery) bool {
	return d.heldBy == 0 && !d.heldMaintenance && (!f.dests[d.dest].deleted || d.desiredRetire || d.publishedAt == nil)
}

// skipped reports whether the Destination dest is one of dests or of a Connection of conns.
func (f *fakeDB) skipped(dest int64, dests, conns []int64) bool {
	c := f.dests[dest].connection
	return slices.Contains(dests, dest) || c != nil && slices.Contains(conns, *c)
}

func (f *fakeDB) ClaimDueDeliveries(_ context.Context, arg dbgen.ClaimDueDeliveriesParams) (
	[]dbgen.ClaimDueDeliveriesRow, error) {
	return f.claimDeliveries("ClaimDueDeliveries", arg)
}

// ClaimDueDeliveriesPastBroken claims the rows ClaimDueDeliveries claims, as the query does.
func (f *fakeDB) ClaimDueDeliveriesPastBroken(_ context.Context, arg dbgen.ClaimDueDeliveriesPastBrokenParams) (
	[]dbgen.ClaimDueDeliveriesPastBrokenRow, error) {
	rows, err := f.claimDeliveries("ClaimDueDeliveriesPastBroken", dbgen.ClaimDueDeliveriesParams(arg))
	out := make([]dbgen.ClaimDueDeliveriesPastBrokenRow, len(rows))
	for i, r := range rows {
		out[i] = dbgen.ClaimDueDeliveriesPastBrokenRow(r)
	}
	return out, err
}

// BrokenFronts says for each rank whether its first 32 pending deliveries due by Due, by due time and then by the
// order of the fake's rows, all belong to Broken Destinations, whatever their lease or Storm.
func (f *fakeDB) BrokenFronts(_ context.Context, arg dbgen.BrokenFrontsParams) ([]dbgen.BrokenFrontsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("BrokenFronts"); err != nil {
		return nil, err
	}
	var out []dbgen.BrokenFrontsRow
	for _, r := range [][2]bool{{true, false}, {true, true}, {false, false}, {false, true}} {
		var due []*fakeDelivery
		for _, d := range f.deliveries {
			if d.state == "pending" && !d.heldMaintenance && !d.next.After(arg.Due) && d.urgent == r[0] &&
				d.configOnly == r[1] {
				due = append(due, d)
			}
		}
		slices.SortStableFunc(due, func(a, b *fakeDelivery) int { return a.next.Compare(b.next) })
		broken := len(due) >= 32 && !slices.ContainsFunc(due[:32], func(d *fakeDelivery) bool {
			return f.healthy(d.dest)
		})
		out = append(out, dbgen.BrokenFrontsRow{Urgent: r[0], ConfigurationOnly: r[1],
			Broken: pgtype.Bool{Bool: broken, Valid: true}})
	}
	return out, nil
}

// claimDeliveries is the claim of ClaimDueDeliveries, counted as name.
func (f *fakeDB) claimDeliveries(name string, arg dbgen.ClaimDueDeliveriesParams) ([]dbgen.ClaimDueDeliveriesRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = append(f.claims, fmt.Sprintf("%s %v %v", name, arg.Urgent, arg.ConfigurationOnly))
	if err := f.call(name); err != nil {
		return nil, err
	}
	var due []*fakeDelivery
	for _, d := range f.deliveries {
		if d.state == "pending" && !d.next.After(arg.Due) && (d.owner == "" || !d.until.After(arg.Now)) &&
			f.healthy(d.dest) && f.work(d) && d.urgent == arg.Urgent && d.configOnly == arg.ConfigurationOnly &&
			!f.skipped(d.dest, arg.SkipDestinations, arg.SkipConnections) {
			due = append(due, d)
		}
	}
	// next_attempt_at, then last_delivered_at NULLS FIRST, then id, as the query orders.
	slices.SortFunc(due, func(a, b *fakeDelivery) int {
		if c := a.next.Compare(b.next); c != 0 {
			return c
		}
		if (a.lastDelivered == nil) != (b.lastDelivered == nil) {
			if a.lastDelivered == nil {
				return -1
			}
			return 1
		}
		if a.lastDelivered != nil {
			if c := a.lastDelivered.Compare(*b.lastDelivered); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.id, b.id)
	})
	var out []dbgen.ClaimDueDeliveriesRow
	for _, d := range due {
		if len(out) == int(arg.Lim) {
			break
		}
		d.owner, d.until = arg.Owner, arg.LeaseUntil
		out = append(out, dbgen.ClaimDueDeliveriesRow{ID: d.id, NextAttemptAt: d.next,
			LastDeliveredAt: tz(d.lastDelivered)})
	}
	// The order of RETURNING is not guaranteed; the worker sorts.
	slices.Reverse(out)
	return out, nil
}

func (f *fakeDB) GetLeasedDelivery(_ context.Context, arg dbgen.GetLeasedDeliveryParams) (dbgen.GetLeasedDeliveryRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetLeasedDelivery"); err != nil {
		return dbgen.GetLeasedDeliveryRow{}, err
	}
	d := f.delivery(arg.ID)
	if d == nil || d.owner != arg.Owner || !d.until.After(arg.Now) {
		return dbgen.GetLeasedDeliveryRow{}, pgx.ErrNoRows
	}
	ds := f.dests[d.dest]
	out := dbgen.GetLeasedDeliveryRow{ID: d.id, AlertGroupID: d.group, DesiredVersion: d.version,
		DesiredPayload: d.payload, DesiredHash: d.hash, DesiredReceivedAt: tz(d.receivedAt), PublicationLoud: d.loud,
		PublishedByConfiguration: d.byConfiguration,
		LateNote:                 d.lateNote, RepublishedAfterDelete: d.republished, DesiredRetire: d.desiredRetire,
		ActualHash: d.actualHash, MessageID: txt(d.messageID), MessageUrl: txt(d.messageURL),
		PublishedAt: tz(d.publishedAt), Publications: d.publications, ResponseValues: valuesOf(d.responseValues),
		ThreadOpened: d.threadOpened, PublicationStartedAt: tz(d.started), Attempts: d.attempts, DestinationID: ds.id,
		DestinationPublicID: ds.publicID, DestinationName: ds.name, DestinationType: ds.typ,
		ConnectionID: nullInt(ds.connection), DestinationHealth: ds.health, GroupCreatedAt: d.updated,
		TelegramChannelChatID: nullInt(ds.tgChannel), TelegramDiscussionChatID: nullInt(ds.tgGroup), WrongTelegramChannel: d.wrongChannel(ds),
		DestinationDeleted: ds.deleted,
		ActualButtonKeyID:  txt(d.actualKey), ThreadAnchorID: txt(d.anchorID), ActualStatus: txt(d.actualStatus),
		PastEditWindow: d.pastEditWindow, RepublicationStartedAt: tz(d.restarted), Urgent: d.urgent,
		ConfigurationOnly: d.configOnly, HeldByMaintenance: d.heldMaintenance,
		PublishedAfterMaintenanceAt: d.publishedAfter}
	if d.storm != 0 {
		out.StormID = pgtype.Int8{Int64: d.storm, Valid: true}
		return out, nil
	}
	g := f.groups[d.group]
	out.AlertGroupPublicID, out.Number, out.GroupStatus, out.GroupCreatedAt, out.GroupResolvedAt = g.publicID,
		g.number, g.status, g.created, tz(g.resolvedAt)
	out.GroupUnpublished, out.GroupKeptBack = !g.published, g.keptBack
	out.AttachedToID = pgtype.Int8{Int64: 1, Valid: g.attached}
	return out, nil
}

func (f *fakeDB) GetPublicationState(_ context.Context, arg dbgen.GetPublicationStateParams) (
	dbgen.GetPublicationStateRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetPublicationState"); err != nil {
		return dbgen.GetPublicationStateRow{}, err
	}
	d := f.delivery(arg.ID)
	if d == nil || d.owner != arg.Owner || !d.until.After(arg.Now) {
		return dbgen.GetPublicationStateRow{}, pgx.ErrNoRows
	}
	g := f.groups[d.group]
	return dbgen.GetPublicationStateRow{AttachedToID: pgtype.Int8{Int64: 1, Valid: g.attached},
		KeptBack: g.keptBack || d.heldMaintenance, PublicationLoud: d.loud,
		LateNote: d.lateNote && g.status == "resolved" && g.resolvedAt != nil}, nil
}

// HoldLeased reads kept_back of the Alert Group as it is when it runs, as the query does under its lock, and holds the
// leased delivery, due at infinity, while it is kept back; otherwise it frees the delivery, due no later than Now.
func (f *fakeDB) HoldLeased(_ context.Context, arg dbgen.HoldLeasedParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("HoldLeased"); err != nil {
		return false, err
	}
	d := f.delivery(arg.ID)
	if d.owner != arg.Owner {
		return false, pgx.ErrNoRows
	}
	g := f.groups[arg.AlertGroupID]
	kept := g != nil && g.keptBack
	d.heldMaintenance, d.owner, d.until, d.updated = kept, "", time.Time{}, arg.Now
	d.pastEditWindow = d.pastEditWindow || arg.PastEditWindow
	switch {
	case kept:
		d.next = infinity
	case d.next.After(arg.Now):
		d.next = arg.Now
	}
	return kept, nil
}

func (f *fakeDB) GetMaintenanceUntil(_ context.Context, arg dbgen.GetMaintenanceUntilParams) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetMaintenanceUntil"); err != nil {
		return time.Time{}, err
	}
	if g := f.groups[arg.AlertGroupID]; g != nil {
		return g.maintenanceUntil, nil
	}
	return time.Time{}, nil
}

func (f *fakeDB) RenewDeliveryLease(_ context.Context, arg dbgen.RenewDeliveryLeaseParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RenewDeliveryLease"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); d.owner == arg.Owner {
		d.until = arg.LeaseUntil
	}
	return nil
}

func (f *fakeDB) RenewHeldDeliveryLease(_ context.Context, arg dbgen.RenewHeldDeliveryLeaseParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RenewHeldDeliveryLease"); err != nil {
		return 0, err
	}
	if d := f.delivery(arg.ID); d.owner == arg.Owner && d.until.After(arg.Now) {
		d.until = arg.LeaseUntil
		return 1, nil
	}
	return 0, nil
}

func (f *fakeDB) RenewHeldReplyLease(_ context.Context, arg dbgen.RenewHeldReplyLeaseParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RenewHeldReplyLease"); err != nil {
		return 0, err
	}
	if r := f.reply(arg.ID); r.delivery == arg.DeliveryID && r.owner == arg.Owner && r.until.After(arg.Now) {
		if arg.BridgeRoot.Valid {
			d := f.delivery(r.delivery)
			var owner string
			if arg.AtTurn {
				owner = arg.Owner
			}
			if !d.bridgeRootReady(owner) || d.messageID == nil || *d.messageID != arg.BridgeRoot.String {
				r.owner, r.until = "", time.Time{}
				return 0, nil
			}
		}
		r.until = arg.LeaseUntil
		return 1, nil
	}
	return 0, nil
}

func (f *fakeDB) RenewReplyLease(_ context.Context, arg dbgen.RenewReplyLeaseParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RenewReplyLease"); err != nil {
		return 0, err
	}
	f.replyLocks = append(f.replyLocks, "reply")
	if r := f.reply(arg.ID); r.owner == arg.Owner && r.until.After(arg.Now) {
		r.until = arg.LeaseUntil
		return 1, nil
	}
	return 0, nil
}

func (f *fakeDB) MarkDelivered(_ context.Context, arg dbgen.MarkDeliveredParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("MarkDelivered"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); d.owner == arg.Owner && d.version == arg.Version {
		d.state, d.receivedAt, d.owner, d.until, d.configOnly = "delivered", nil, "", time.Time{}, false
		d.pastEditWindow = d.pastEditWindow || arg.PastEditWindow
		d.attempts, d.firstFailed, d.errorClass, d.lastError = 0, nil, nil, nil
	}
	return nil
}

func (f *fakeDB) RescheduleDelivery(_ context.Context, arg dbgen.RescheduleDeliveryParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RescheduleDelivery"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); d.owner == arg.Owner {
		d.next, d.owner, d.until = arg.At, "", time.Time{}
	}
	return nil
}

func (f *fakeDB) TryShareUpdateLock(_ context.Context, arg dbgen.TryShareUpdateLockParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("TryShareUpdateLock"); err != nil {
		return false, err
	}
	if arg.LockClass != db.TelegramUpdateLockClass {
		return false, errors.New("the wrong lock class")
	}
	f.updateLocks = append(f.updateLocks, arg.ConnectionID)
	return !f.busyConns[arg.ConnectionID], nil
}

func (f *fakeDB) StartPublication(_ context.Context, arg dbgen.StartPublicationParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("StartPublication"); err != nil {
		return 0, err
	}
	d := f.delivery(arg.ID)
	if d.owner != arg.Owner {
		return 0, nil
	}
	if arg.Waiting {
		if !d.until.After(arg.RealNow) || d.state != "pending" || d.desiredRetire || d.heldMaintenance ||
			d.heldBy != 0 || d.publishedAfter != arg.PublishedAfter {
			return 0, nil
		}
	}
	if !arg.Keep || d.started == nil {
		d.started = at(arg.Now)
	}
	return 1, nil
}

func (f *fakeDB) StartRepublication(_ context.Context, arg dbgen.StartRepublicationParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("StartRepublication"); err != nil {
		return err
	}
	// republication_started_at = coalesce(republication_started_at, @now)
	if d := f.delivery(arg.ID); arg.OrgID == orgID && d.owner == arg.Owner && d.restarted == nil {
		d.restarted, d.updated = at(arg.Now), arg.Now
	}
	return nil
}

func (f *fakeDB) RecordDelivered(_ context.Context, arg dbgen.RecordDeliveredParams) (dbgen.RecordDeliveredRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordDelivered"); err != nil {
		return dbgen.RecordDeliveredRow{}, err
	}
	d := f.delivery(arg.ID)
	if d.owner != arg.Owner {
		return dbgen.RecordDeliveredRow{}, pgx.ErrNoRows
	}
	ended := endedRow(d)
	raced := ended && d.publishedAt == nil && arg.Published
	g := f.groups[d.group]
	left := f.dests[d.dest].deleted || g == nil || (!slices.Contains(f.routeDests[g.route], d.dest) &&
		!f.teamReaches(g, d.dest))
	// desired_retire = d.desired_retire OR (f.raced AND d.storm_id IS NULL AND f.left_destination)
	retire, err := notNull("desired_retire", sqlIs(d.desiredRetire).or(sqlIs(raced).and(sqlIs(d.storm == 0)).and(
		sqlIs(left))))
	if err != nil {
		return dbgen.RecordDeliveredRow{}, err
	}
	// A replayed Publication keeps the actual version, leaves actual_hash and actual_status NULL and keeps the
	// receipt time.
	sameHash := arg.PublishedProfileHash == nil || bytes.Equal(d.hash, arg.Hash)
	if arg.Replayed {
		d.actualHash, d.actualStatus = nil, nil
	} else {
		d.actualVersion, d.actualHash, d.receivedAt, d.actualStatus = arg.Version, arg.Hash, nil, strOf(arg.ActualStatus)
		if arg.PublishedProfileHash != nil {
			d.actualHash = arg.PublishedProfileHash
			if arg.Published && d.publications == 0 && !ended && !d.desiredRetire && d.version == arg.Version && sameHash {
				d.hash = arg.PublishedProfileHash
			}
		}
	}
	d.actualKey = strOf(arg.ButtonKeyID)
	if arg.TelegramChannelChatID.Valid {
		d.tgPostChannel = arg.TelegramChannelChatID.Int64
	}
	if arg.MessageID.Valid {
		d.messageID = strOf(arg.MessageID)
	}
	if arg.MessageUrl.Valid {
		d.messageURL = strOf(arg.MessageUrl)
	}
	if arg.ThreadRef.Valid {
		d.anchorID = strOf(arg.ThreadRef)
	}
	if arg.Published {
		// coalesce(d.published_at, CASE WHEN @replayed THEN d.publication_started_at END, @now)
		switch {
		case d.publishedAt != nil:
		case arg.Replayed && d.started != nil:
			d.publishedAt = at(*d.started)
		default:
			d.publishedAt = at(arg.Now)
		}
		d.publications, d.restarted = d.publications+1, nil
		d.responseValues, d.threadOpened = map[string]string{}, false
		_ = json.Unmarshal(arg.ResponseValues, &d.responseValues)
	}
	d.possibleDuplicate = d.possibleDuplicate || arg.PossibleDuplicate
	d.lastDelivered = at(arg.Now)
	switch { // the old desired_retire, as every SET expression reads the row before the update
	case ended && !raced:
	case raced && d.storm != 0:
		d.state = "retired"
	case raced && left:
		d.state = "pending"
	case d.version == arg.Version && sameHash && !d.desiredRetire && !arg.Replayed:
		d.state, d.configOnly = "delivered", false
	default:
		d.state = "pending"
	}
	if !ended || raced {
		// withheld_reason: CASE WHEN f.ended AND NOT f.raced THEN d.withheld_reason END
		d.withheldReason = nil
	}
	d.desiredRetire = retire
	// A Publication ends the hold of a Maintenance window: held_by_maintenance AND NOT @published.
	if d.heldMaintenance && !arg.Published {
		d.attempts, d.errorClass, d.lastError, d.owner, d.until = 0, nil, nil, "", time.Time{}
	} else {
		d.heldMaintenance = false
		d.next, d.attempts, d.errorClass, d.lastError, d.owner, d.until = arg.Now, 0, nil, nil, "", time.Time{}
	}
	d.firstFailed = nil
	r := dbgen.RecordDeliveredRow{State: d.state, PublishedAt: tz(d.publishedAt), Urgent: d.urgent}
	if arg.PublishedProfileHash != nil && d.state == "delivered" {
		r.PublishedProfilePayload = d.payload
	}
	return r, nil
}

func (f *fakeDB) RecordRepublished(_ context.Context, arg dbgen.RecordRepublishedParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordRepublished"); err != nil {
		return 0, err
	}
	d := f.delivery(arg.ID)
	if arg.OrgID != orgID || d.owner != arg.Owner {
		return 0, nil
	}
	if d.messageID != nil {
		d.superseded = append(d.superseded, *d.messageID)
		if d.actualKey != nil {
			d.supersededKeys = append(d.supersededKeys, *d.actualKey)
		}
	}
	d.messageID, d.messageURL, d.anchorID = &arg.MessageID, strOf(arg.MessageUrl), strOf(arg.ThreadRef)
	// published_at = CASE WHEN @replayed THEN coalesce(republication_started_at, @now) ELSE @now END
	d.publishedAt, d.lastDelivered = at(arg.Now), at(arg.Now)
	if arg.Replayed && d.restarted != nil {
		d.publishedAt = at(*d.restarted)
	}
	d.restarted, d.possibleDuplicate = nil, d.possibleDuplicate || arg.PossibleDuplicate
	d.publications++
	if arg.Replayed {
		d.actualHash, d.actualStatus = nil, nil
	} else {
		d.actualVersion, d.actualHash, d.receivedAt, d.actualStatus = arg.Version, arg.Hash, nil, strOf(arg.ActualStatus)
	}
	d.actualKey, d.pastEditWindow = strOf(arg.ButtonKeyID), false
	switch {
	case endedRow(d):
	case d.version == arg.Version && !d.desiredRetire && !arg.Replayed:
		d.state, d.configOnly = "delivered", false
	default:
		d.state = "pending"
	}
	d.next, d.attempts, d.firstFailed, d.errorClass, d.lastError = arg.Now, 0, nil, nil, nil
	d.owner, d.until, d.updated = "", time.Time{}, arg.Now
	return 1, nil
}

func (f *fakeDB) RecordEditWindowClosed(_ context.Context, arg dbgen.RecordEditWindowClosedParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordEditWindowClosed"); err != nil {
		return 0, err
	}
	d := f.delivery(arg.ID)
	if arg.OrgID != orgID || d.owner != arg.Owner {
		return 0, nil
	}
	d.pastEditWindow, d.next, d.owner, d.until, d.updated = true, arg.Now, "", time.Time{}, arg.Now
	d.attempts, d.firstFailed, d.errorClass, d.lastError = 0, nil, nil, nil
	return 1, nil
}

func (f *fakeDB) RecordDeliveryRetry(_ context.Context, arg dbgen.RecordDeliveryRetryParams) (
	dbgen.RecordDeliveryRetryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordDeliveryRetry"); err != nil {
		return dbgen.RecordDeliveryRetryRow{}, err
	}
	d := f.delivery(arg.ID)
	if d.owner != arg.Owner {
		return dbgen.RecordDeliveryRetryRow{}, pgx.ErrNoRows
	}
	if arg.Counted {
		d.attempts++
		if d.firstFailed == nil {
			d.firstFailed = at(arg.Now)
		}
	}
	if d.publishedAt == nil && !arg.KeepStarted {
		d.started = nil
	}
	if !arg.KeepStarted {
		d.restarted = nil
	}
	d.next, d.owner, d.until = arg.At, "", time.Time{}
	if !arg.Cancelled {
		d.errorClass, d.lastError = strOf(arg.ErrorClass), strOf(arg.Error)
	}
	if d.heldMaintenance {
		d.next = infinity
	}
	return dbgen.RecordDeliveryRetryRow{Attempts: d.attempts, FirstFailedAt: tz(d.firstFailed)}, nil
}

func (f *fakeDB) RecordThreadRef(_ context.Context, arg dbgen.RecordThreadRefParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordThreadRef"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); arg.OrgID == orgID && d != nil && d.messageID != nil && *d.messageID == arg.MessageID {
		d.anchorID, d.updated = &arg.ThreadRef, arg.Now
	}
	return nil
}

// limiterOf is the capacity and the refill per second of a bucket.
func (f *fakeDB) limiterOf(k bucketKey) (float64, float64) {
	if k.kind == "destination" {
		d := f.dests[k.id]
		return float64(d.limit), float64(d.limit) / float64(d.per)
	}
	if l, ok := f.connLimits[k.id]; ok {
		return float64(l[0]), float64(l[0]) / float64(l[1])
	}
	return connLimit, connLimit / connPer
}

// The limiter of every Connection of the fake.
const (
	connLimit = 1000.0
	connPer   = 1.0
)

func keysOf(dest, conn pgtype.Int8) []bucketKey {
	var out []bucketKey
	if dest.Valid {
		out = append(out, bucketKey{"destination", dest.Int64})
	}
	if conn.Valid {
		out = append(out, bucketKey{"connection", conn.Int64})
	}
	return out
}

func (f *fakeDB) EnsureBuckets(_ context.Context, arg dbgen.EnsureBucketsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("EnsureBuckets"); err != nil {
		return err
	}
	for _, k := range keysOf(arg.DestinationID, arg.ConnectionID) {
		if f.buckets[k] == nil {
			c, _ := f.limiterOf(k)
			f.buckets[k] = &fakeBucket{tokens: c, refilled: arg.Now}
		}
	}
	return nil
}

func (f *fakeDB) TakeTokens(_ context.Context, arg dbgen.TakeTokensParams) (dbgen.TakeTokensRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("TakeTokens"); err != nil {
		return dbgen.TakeTokensRow{}, err
	}
	keys := keysOf(arg.DestinationID, arg.ConnectionID)
	avail := map[bucketKey]float64{}
	ok := len(keys) > 0
	var due time.Time
	dues := map[string]time.Time{}
	for _, k := range keys {
		c, rate := f.limiterOf(k)
		b := f.buckets[k]
		a := math.Min(c, b.tokens+arg.Now.Sub(b.refilled).Seconds()*rate)
		avail[k] = a
		if a < 1 {
			ok = false
			d := arg.Now.Add(time.Duration((1 - a) / rate * float64(time.Second)))
			dues[k.kind] = d
			if d.After(due) {
				due = d
			}
		}
	}
	if !ok {
		zero := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
		return dbgen.TakeTokensRow{Due: cmp.Or(due, zero), DestinationDue: cmp.Or(dues["destination"], zero),
			ConnectionDue: cmp.Or(dues["connection"], zero)}, nil
	}
	for _, k := range keys {
		f.buckets[k].tokens, f.buckets[k].refilled = avail[k]-1, arg.Now
	}
	return dbgen.TakeTokensRow{Taken: true, Due: time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)}, nil
}

func (f *fakeDB) LimiterDues(_ context.Context, arg dbgen.LimiterDuesParams) ([]dbgen.LimiterDuesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LimiterDues"); err != nil {
		return nil, err
	}
	var keys []bucketKey
	for _, id := range arg.DestinationIds {
		keys = append(keys, bucketKey{"destination", id})
	}
	for _, id := range arg.ConnectionIds {
		keys = append(keys, bucketKey{"connection", id})
	}
	var out []dbgen.LimiterDuesRow
	for _, k := range keys {
		b := f.buckets[k]
		if b == nil {
			continue
		}
		c, rate := f.limiterOf(k)
		a := math.Min(c, b.tokens+arg.Now.Sub(b.refilled).Seconds()*rate)
		out = append(out, dbgen.LimiterDuesRow{Kind: k.kind, ID: k.id,
			Due: arg.Now.Add(time.Duration(math.Max(0, 1-a) / rate * float64(time.Second)))})
	}
	return out, nil
}

func (f *fakeDB) HoldBucket(_ context.Context, arg dbgen.HoldBucketParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("HoldBucket"); err != nil {
		return err
	}
	if b := f.buckets[bucketKey{arg.SubjectKind, arg.SubjectID}]; b != nil && b.refilled.Before(arg.Until) {
		b.tokens, b.refilled = 1, arg.Until
	}
	return nil
}

func (d *fakeDelivery) bridgeRootReady(replyOwner string) bool {
	if d.state != "pending" {
		return true
	}
	if d.restarted != nil || d.owner != "" && (!d.configOnly || d.owner != replyOwner) {
		return false
	}
	if d.desiredRetire || d.actualHash != nil && bytes.Equal(d.actualHash, d.hash) {
		return true
	}
	var msg delivery.Message
	return d.actualStatus != nil && json.Unmarshal(d.payload, &msg) == nil && !msg.Attached &&
		*d.actualStatus == msg.Colour
}

func (f *fakeDB) replyHasRoot(r *fakeReply, owner string, active []int64) bool {
	d := f.delivery(r.delivery)
	if f.dests[r.dest].typ == delivery.TypeBridge && (r.event == "attached" || r.event == "detached") {
		return d.publishedAt != nil && (d.bridgeRootReady("") || d.owner == owner && slices.Contains(active, d.id))
	}
	return d.publishedAt != nil
}

func (f *fakeDB) ClaimDueReplies(_ context.Context, arg dbgen.ClaimDueRepliesParams) ([]dbgen.ClaimDueRepliesRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ClaimDueReplies"); err != nil {
		return nil, err
	}
	stopAt := make(map[int64]time.Time)
	for i, id := range arg.StopConnections {
		stopAt[id] = earliestTime(stopAt[id], arg.StopAt[i])
	}
	connection := func(r *fakeReply) int64 {
		if id := f.dests[r.dest].connection; id != nil {
			return *id
		}
		return 0
	}
	var due []*fakeReply
	for _, r := range f.replies {
		if (r.state != "collecting" && r.state != "pending") || r.next.After(arg.Due) ||
			(r.owner != "" && r.until.After(arg.Now)) || !f.replyHasRoot(r, arg.Owner, arg.ActiveDeliveries) ||
			!f.healthy(r.dest) ||
			f.skipped(r.dest, arg.SkipDestinations, arg.SkipConnections) {
			continue
		}
		if stop, ok := stopAt[connection(r)]; ok && r.next.After(stop) {
			continue
		}
		if slices.ContainsFunc(f.replies, func(p *fakeReply) bool {
			return p.delivery == r.delivery && p.state == "pending" && p.id < r.id
		}) {
			continue
		}
		due = append(due, r)
	}
	slices.SortFunc(due, func(a, b *fakeReply) int { return cmp.Or(a.next.Compare(b.next), cmp.Compare(a.id, b.id)) })
	// The SQL limits the combined due order before keeping one reply
	// per Connection with an edit. A reply wins a tie with an edit.
	edits := slices.Clone(arg.EditTimes)
	slices.SortFunc(edits, time.Time.Compare)
	var out []dbgen.ClaimDueRepliesRow
	seen := make(map[int64]bool)
	earlier, chosen := 0, 0
	for _, r := range due {
		for earlier < len(edits) && edits[earlier].Before(r.next) {
			earlier++
		}
		if earlier+chosen >= int(arg.Lim) {
			break
		}
		chosen++
		id := connection(r)
		if _, limited := stopAt[id]; limited && seen[id] {
			continue
		}
		seen[id] = true
		r.owner, r.until, r.state = arg.Owner, arg.LeaseUntil, "pending"
		out = append(out, dbgen.ClaimDueRepliesRow{ID: r.id, NextAttemptAt: r.next, DeliveryID: r.delivery, ConnectionID: id})
	}
	for i := range out {
		out[i].ChosenCount = int64(chosen)
	}
	// The order of RETURNING is not guaranteed; the worker sorts.
	slices.Reverse(out)
	return out, nil
}

func (f *fakeDB) LockReplyDelivery(_ context.Context, arg dbgen.LockReplyDeliveryParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockReplyDelivery"); err != nil {
		return err
	}
	if arg.OrgID == orgID && f.reply(arg.ID) != nil {
		f.replyLocks = append(f.replyLocks, "delivery")
	}
	return nil
}

func (f *fakeDB) GetLeasedReply(_ context.Context, arg dbgen.GetLeasedReplyParams) (dbgen.GetLeasedReplyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetLeasedReply"); err != nil {
		return dbgen.GetLeasedReplyRow{}, err
	}
	r := f.reply(arg.ID)
	if r == nil || r.owner != arg.Owner || !r.until.After(arg.Now) {
		return dbgen.GetLeasedReplyRow{}, pgx.ErrNoRows
	}
	d, ds, g := f.delivery(r.delivery), f.dests[r.dest], f.groups[r.group]
	return dbgen.GetLeasedReplyRow{ID: r.id, DeliveryID: r.delivery, AlertGroupID: r.group, Event: r.event,
		EventSeqs: r.seqs, EventData: r.data, RetentionAlertDetailsDays: 90, Loudness: r.loudness, Mentions: r.mentions, Fingerprints: r.fingerprints,
		Attempts: r.attempts, MessageID: txt(d.messageID), ThreadState: d.threadState, ThreadAnchorID: txt(d.anchorID),
		ThreadChainLastID: txt(d.chainLastID), RepublishedAfterDelete: d.republished,
		PublicationStartedAt: tz(d.started), DestinationID: ds.id,
		DestinationPublicID: ds.publicID, DestinationName: ds.name, DestinationType: ds.typ,
		ConnectionID: nullInt(ds.connection), TelegramChannelChatID: nullInt(ds.tgChannel), WrongTelegramChannel: d.wrongChannel(ds), ChangedDiscussion: d.changedDiscussion(ds),
		TelegramDiscussionChatID: nullInt(ds.tgGroup), AlertGroupPublicID: g.publicID, Number: g.number, Title: g.title,
		Status: g.status, Urgent: g.urgent, Language: f.routes[g.route].language, DesiredPayload: d.payload,
		PublishedAt:    tz(d.publishedAt),
		ResponseValues: valuesOf(d.responseValues), ThreadOpened: d.threadOpened,
		PageID: pgtype.Int8{Int64: r.page, Valid: r.page != 0}, PagedUserIds: r.pagedUsers,
		PageSource: pgtype.Text{String: r.pageSource, Valid: r.pageSource != ""}, Attached: g.attached}, nil
}

func (f *fakeDB) DropLeasedReply(_ context.Context, arg dbgen.DropLeasedReplyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DropLeasedReply"); err != nil {
		return err
	}
	if r := f.reply(arg.ID); r.owner == arg.Owner {
		r.state, r.owner, r.until = "dropped", "", time.Time{}
	}
	return nil
}

// valuesOf is the JSON object of extracted values as a column holds it.
func valuesOf(values map[string]string) []byte {
	if values == nil {
		values = map[string]string{}
	}
	b, _ := json.Marshal(values)
	return b
}

func (f *fakeDB) RecordThreadOpened(_ context.Context, arg dbgen.RecordThreadOpenedParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordThreadOpened"); err != nil {
		return err
	}
	d := f.delivery(arg.ID)
	if d.publishedAt == nil || !d.publishedAt.Equal(arg.PublishedAt) {
		return nil
	}
	if d.responseValues == nil {
		d.responseValues = map[string]string{}
	}
	added := map[string]string{}
	_ = json.Unmarshal(arg.ResponseValues, &added)
	for k, v := range added {
		d.responseValues[k] = v
	}
	d.threadOpened, d.updated = true, arg.Now
	return nil
}

func (f *fakeDB) SetDestinationTemplateError(_ context.Context, arg dbgen.SetDestinationTemplateErrorParams) (
	[]dbgen.SetDestinationTemplateErrorRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetDestinationTemplateError"); err != nil {
		return nil, err
	}
	ds := f.dests[arg.ID]
	if ds.templateError != nil {
		return nil, nil
	}
	text := arg.Error
	ds.templateError = &text
	return []dbgen.SetDestinationTemplateErrorRow{{PublicID: ds.publicID, Name: ds.name}}, nil
}

func (f *fakeDB) ClearDestinationTemplateError(_ context.Context, arg dbgen.ClearDestinationTemplateErrorParams) (
	[]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ClearDestinationTemplateError"); err != nil {
		return nil, err
	}
	ds := f.dests[arg.ID]
	if ds.templateError == nil {
		return nil, nil
	}
	ds.templateError = nil
	return []string{ds.publicID}, nil
}

func (f *fakeDB) RecordSystemEntry(_ context.Context, e groups.SystemEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordSystemEntry"); err != nil {
		return err
	}
	f.system = append(f.system, e)
	return nil
}

func (f *fakeDB) DB() dbgen.DBTX { return nil }

func (f *fakeDB) RescheduleReply(_ context.Context, arg dbgen.RescheduleReplyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RescheduleReply"); err != nil {
		return err
	}
	if r := f.reply(arg.ID); r.owner == arg.Owner {
		r.next, r.owner, r.until = arg.At, "", time.Time{}
	}
	return nil
}

func (f *fakeDB) RecordReplySent(_ context.Context, arg dbgen.RecordReplySentParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordReplySent"); err != nil {
		return 0, err
	}
	f.replyLocks = append(f.replyLocks, "sent")
	if r := f.reply(arg.ID); r.owner == arg.Owner {
		r.state, r.sentAt, r.messageID, r.owner, r.until = "sent", at(arg.Now), strOf(arg.MessageID), "", time.Time{}
		r.buttonKeyID = strOf(arg.ButtonKeyID)
		if arg.PagedUserIds != nil {
			r.pagedUsers = arg.PagedUserIds
		}
		return 1, nil
	}
	return 0, nil
}

func (f *fakeDB) RecordReplyRetry(_ context.Context, arg dbgen.RecordReplyRetryParams) (dbgen.RecordReplyRetryRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordReplyRetry"); err != nil {
		return dbgen.RecordReplyRetryRow{}, err
	}
	r := f.reply(arg.ID)
	if r.owner != arg.Owner {
		return dbgen.RecordReplyRetryRow{}, pgx.ErrNoRows
	}
	if arg.Counted {
		r.attempts++
		if r.firstFailed == nil {
			r.firstFailed = at(arg.Now)
		}
	}
	r.next, r.errorClass, r.lastError, r.owner, r.until = arg.At, strOf(arg.ErrorClass), strOf(arg.Error), "",
		time.Time{}
	return dbgen.RecordReplyRetryRow{Attempts: r.attempts, FirstFailedAt: tz(r.firstFailed)}, nil
}

// fakeWork is a row of work of NextDeliveryWork: when it is due and its lease.
type fakeWork struct {
	next, until time.Time
	owner       string
}

func (w fakeWork) free(now time.Time) bool { return w.owner == "" || !w.until.After(now) }

// fakeQueues is the work of NextDeliveryWork by queue: the deliveries of each Destination, the Thread replies, the head
// events of outgoing webhooks, and the due times of the Broken probes.
type fakeQueues struct {
	deliveries      map[int64][]fakeWork
	replies, events []fakeWork
	probes          []time.Time
}

func (f *fakeDB) queues(dests, conns []int64) fakeQueues {
	q := fakeQueues{deliveries: map[int64][]fakeWork{}}
	skipped := func(dest int64) bool { return f.skipped(dest, dests, conns) }
	for _, d := range f.deliveries {
		if d.state == "pending" && (f.healthy(d.dest) || f.dests[d.dest].probeOnNext) && f.work(d) &&
			!skipped(d.dest) {
			q.deliveries[d.dest] = append(q.deliveries[d.dest], fakeWork{next: d.next, owner: d.owner, until: d.until})
		}
	}
	for _, ds := range f.dests {
		if ds.health == "broken" && (!ds.deleted || f.pendingOf(ds.id)) && !ds.probeOnNext {
			q.probes = append(q.probes, *ds.nextProbe)
		}
	}
	for _, r := range f.replies {
		if (r.state == "collecting" || r.state == "pending") && f.replyHasRoot(r, "", nil) &&
			f.healthy(r.dest) && !skipped(r.dest) && !slices.ContainsFunc(f.replies, func(p *fakeReply) bool {
			return p.delivery == r.delivery && p.state == "pending" && p.id < r.id
		}) {
			q.replies = append(q.replies, fakeWork{next: r.next, owner: r.owner, until: r.until})
		}
	}
	f.eventWork(func(next time.Time, owner string, until time.Time) {
		q.events = append(q.events, fakeWork{next: next, owner: owner, until: until})
	}, skipped)
	return q
}

// firstWork is the first row of a queue, by due time and then by the order of the fake's rows.
func firstWork(ws []fakeWork) (fakeWork, bool) {
	if len(ws) == 0 {
		return fakeWork{}, false
	}
	return slices.MinFunc(ws, func(a, b fakeWork) int { return a.next.Compare(b.next) }), true
}

// NextDeliveryWork reads the first row of each queue, as the query does: a free one is its queue's earliest free work,
// and a leased one names its queue for NextLeasedWork.
func (f *fakeDB) NextDeliveryWork(_ context.Context, arg dbgen.NextDeliveryWorkParams) (dbgen.NextDeliveryWorkRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("NextDeliveryWork"); err != nil {
		return dbgen.NextDeliveryWorkRow{}, err
	}
	var out dbgen.NextDeliveryWorkRow
	q := f.queues(arg.SkipDestinations, arg.SkipConnections)
	// first notes the first row of a queue and reports whether it is leased.
	first := func(ws []fakeWork) bool {
		w, ok := firstWork(ws)
		switch {
		case !ok:
			return false
		case w.free(arg.Now):
			out.FreeAt = earliestTime(out.FreeAt, w.next)
			return false
		default:
			out.LeaseEnd = earliestTime(out.LeaseEnd, w.until)
			return true
		}
	}
	for dest, ws := range q.deliveries {
		if first(ws) {
			out.LeasedDestinations = append(out.LeasedDestinations, dest)
		}
	}
	slices.Sort(out.LeasedDestinations)
	for _, at := range q.probes {
		out.FreeAt = earliestTime(out.FreeAt, at)
	}
	out.ReplyLeased, out.EventLeased = first(q.replies), first(q.events)
	return out, nil
}

// NextLeasedWork reads behind the leased first rows: the earliest free work of each queue asked for, and the earliest
// end of a lease on its work due before it.
func (f *fakeDB) NextLeasedWork(_ context.Context, arg dbgen.NextLeasedWorkParams) (dbgen.NextLeasedWorkRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("NextLeasedWork"); err != nil {
		return dbgen.NextLeasedWorkRow{}, err
	}
	var out dbgen.NextLeasedWorkRow
	q := f.queues(arg.SkipDestinations, arg.SkipConnections)
	behind := func(ws []fakeWork) {
		var free time.Time
		for _, w := range ws {
			if w.free(arg.Now) {
				free = earliestTime(free, w.next)
			}
		}
		out.FreeAt = earliestTime(out.FreeAt, free)
		for _, w := range ws {
			if !w.free(arg.Now) && (free.IsZero() || w.next.Before(free)) {
				out.LeaseEnd = earliestTime(out.LeaseEnd, w.until)
			}
		}
	}
	for _, dest := range arg.Destinations {
		behind(q.deliveries[dest])
	}
	if arg.Replies {
		behind(q.replies)
	}
	if arg.Events {
		behind(q.events)
	}
	return out, nil
}

// earliestTime is the earlier of a and b, of which the zero time is none.
func earliestTime(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

func (f *fakeDB) InsertDeliveryEvent(_ context.Context, arg dbgen.InsertDeliveryEventParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertDeliveryEvent"); err != nil {
		return err
	}
	f.events = append(f.events, arg)
	return nil
}

// ListOpenMentions is the latest mention event of the Destination per person and target since arg.Since, among the
// people, where it is mention_not_delivered.
func (f *fakeDB) ListOpenMentions(_ context.Context, arg dbgen.ListOpenMentionsParams) ([]dbgen.ListOpenMentionsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListOpenMentions"); err != nil {
		return nil, err
	}
	type key struct{ user, mention, target string }
	latest := map[key]string{}
	var order []key
	for _, e := range f.events {
		if e.OrgID != arg.OrgID || e.DestinationID != arg.DestinationID || e.OccurredAt.Before(arg.Since) ||
			(e.Kind != "mention_not_delivered" && e.Kind != "mention_delivered") {
			continue
		}
		var d struct {
			UserID  *int64          `json:"user_id"`
			Mention json.RawMessage `json:"mention"`
			Target  json.RawMessage `json:"target"`
		}
		if err := json.Unmarshal(e.Detail, &d); err != nil {
			return nil, err
		}
		if d.Target == nil {
			continue
		}
		k := key{"", string(d.Mention), string(d.Target)}
		if d.UserID != nil {
			k.user = strconv.FormatInt(*d.UserID, 10)
		}
		if !slices.Contains(arg.UserIds, k.user) && d.Mention == nil {
			continue
		}
		if _, ok := latest[k]; !ok {
			order = append(order, k)
		}
		latest[k] = e.Kind
	}
	var out []dbgen.ListOpenMentionsRow
	for _, k := range order {
		if latest[k] == "mention_not_delivered" {
			id, _ := strconv.ParseInt(k.user, 10, 64)
			row := dbgen.ListOpenMentionsRow{UserID: id, Target: []byte(k.target)}
			if k.mention != "" {
				row.Mention = []byte(k.mention)
			}
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeDB) GetGroupForDeliveries(_ context.Context, arg dbgen.GetGroupForDeliveriesParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetGroupForDeliveries"); err != nil {
		return 0, err
	}
	for _, g := range f.groups {
		if g.publicID == arg.PublicID {
			return g.id, nil
		}
	}
	return 0, pgx.ErrNoRows
}

func (f *fakeDB) ListGroupDeliveries(_ context.Context, arg dbgen.ListGroupDeliveriesParams) (
	[]dbgen.ListGroupDeliveriesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListGroupDeliveries"); err != nil {
		return nil, err
	}
	var out []dbgen.ListGroupDeliveriesRow
	for _, d := range f.deliveries {
		if d.group != arg.AlertGroupID {
			continue
		}
		ds := f.dests[d.dest]
		entries := d.entries
		if entries == nil {
			entries = []byte("[]")
		}
		out = append(out, dbgen.ListGroupDeliveriesRow{State: d.state, ThreadState: d.threadState, Entries: entries,
			PossibleDuplicate: d.possibleDuplicate, PastEditWindow: d.pastEditWindow, MessageUrl: txt(d.messageURL),
			LastError: txt(d.lastError), WithheldReason: txt(d.withheldReason),
			UpdatedAt: d.updated, DestinationPublicID: ds.publicID, DestinationName: ds.name, DestinationType: ds.typ,
			Health: ds.health, BrokenSince: tz(ds.brokenSince), BrokenReason: txt(ds.brokenReason)})
	}
	slices.SortFunc(out, func(a, b dbgen.ListGroupDeliveriesRow) int {
		return cmp.Compare(a.DestinationName, b.DestinationName)
	})
	return out, nil
}

func (f *fakeDB) CountDeliveryQueues(_ context.Context, arg dbgen.CountDeliveryQueuesParams) (
	[]dbgen.CountDeliveryQueuesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountDeliveryQueues"); err != nil {
		return nil, err
	}
	var out []dbgen.CountDeliveryQueuesRow
	for _, ds := range f.dests {
		if ds.deleted {
			continue
		}
		var n int64
		for _, d := range f.deliveries {
			if d.dest == ds.id && d.state == "pending" && d.heldBy == 0 && !d.heldMaintenance {
				n++
			}
		}
		for _, r := range f.replies {
			if r.dest == ds.id && (r.state == "pending" || r.state == "collecting") && !r.next.After(arg.Now) {
				n++
			}
		}
		n += f.pendingEvents(ds.id)
		out = append(out, dbgen.CountDeliveryQueuesRow{PublicID: ds.publicID, Queued: n})
	}
	return out, nil
}

func (f *fakeDB) GetRetentionDetailsDays(context.Context, int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.details, f.call("GetRetentionDetailsDays")
}

func (f *fakeDB) DeleteExpiredReplies(_ context.Context, arg dbgen.DeleteExpiredRepliesParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteExpiredReplies"); err != nil {
		return 0, err
	}
	var n int64
	f.replies = slices.DeleteFunc(f.replies, func(r *fakeReply) bool {
		if n < int64(arg.BatchSize) && slices.Contains([]string{"sent", "dropped", "not_delivered"}, r.state) &&
			r.created.Before(arg.Cutoff) {
			n++
			return true
		}
		return false
	})
	return n, nil
}

func (f *fakeDB) DeleteExpiredDeliveries(_ context.Context, arg dbgen.DeleteExpiredDeliveriesParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteExpiredDeliveries"); err != nil {
		return 0, err
	}
	waiting := map[int64]bool{}
	for _, r := range f.replies {
		if r.state == "collecting" || r.state == "pending" {
			waiting[r.delivery] = true
		}
	}
	gone := map[int64]bool{}
	var n int64
	f.deliveries = slices.DeleteFunc(f.deliveries, func(d *fakeDelivery) bool {
		g := f.groups[d.group]
		if n < int64(arg.BatchSize) && g != nil && g.status == "resolved" && g.resolvedAt != nil &&
			g.resolvedAt.Before(arg.Cutoff) && d.updated.Before(arg.Cutoff) && d.state != "pending" &&
			(d.owner == "" || !d.until.After(arg.RealNow)) && !waiting[d.id] {
			n++
			gone[d.id] = true
			return true
		}
		return false
	})
	f.replies = slices.DeleteFunc(f.replies, func(r *fakeReply) bool { return gone[r.delivery] })
	return n, nil
}

func (f *fakeDB) RecordNotDelivered(_ context.Context, arg dbgen.RecordNotDeliveredParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordNotDelivered"); err != nil {
		return 0, err
	}
	d := f.delivery(arg.ID)
	if d.owner != arg.Owner {
		return 0, pgx.ErrNoRows
	}
	if d.publishedAt == nil {
		d.started = nil
	}
	d.restarted = nil
	if !endedRow(d) {
		d.state = "not_delivered"
	}
	d.desiredRetire, d.attempts, d.firstFailed, d.errorClass, d.lastError = false, 0, nil, &arg.ErrorClass, &arg.Error
	d.owner, d.until, d.updated = "", time.Time{}, arg.Now
	return d.id, nil
}

func (f *fakeDB) RecordReplyNotDelivered(_ context.Context, arg dbgen.RecordReplyNotDeliveredParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordReplyNotDelivered"); err != nil {
		return 0, err
	}
	r := f.reply(arg.ID)
	if r.owner != arg.Owner {
		return 0, pgx.ErrNoRows
	}
	r.state, r.errorClass, r.lastError, r.owner, r.until = "not_delivered", &arg.ErrorClass, &arg.Error, "",
		time.Time{}
	return r.id, nil
}

func (f *fakeDB) MarkPossibleDuplicate(_ context.Context, arg dbgen.MarkPossibleDuplicateParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("MarkPossibleDuplicate"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); d.owner == arg.Owner {
		d.possibleDuplicate, d.updated = true, arg.Now
	}
	return nil
}

func (f *fakeDB) GetLatestRepublishedAt(_ context.Context, arg dbgen.GetLatestRepublishedAtParams) (time.Time,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetLatestRepublishedAt"); err != nil {
		return time.Time{}, err
	}
	latest := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range f.events {
		if e.Kind == "republished" && e.AlertGroupID.Int64 == arg.AlertGroupID && e.DestinationID ==
			arg.DestinationID && e.OccurredAt.After(latest) {
			latest = e.OccurredAt
		}
	}
	return latest, nil
}

// endedRow reports whether a delivery is in a state that nothing revives.
func endedRow(d *fakeDelivery) bool {
	return slices.Contains([]string{"withheld", "deleted_in_messenger", "retired"}, d.state)
}

func (f *fakeDB) ResetForRepublish(_ context.Context, arg dbgen.ResetForRepublishParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ResetForRepublish"); err != nil {
		return 0, err
	}
	d := f.delivery(arg.ID)
	if d.republished || endedRow(d) {
		return 0, nil
	}
	d.messageID, d.messageURL, d.actualVersion, d.actualHash, d.started = nil, nil, 0, nil, nil
	d.tgPostChannel, d.tgThreadGroup = 0, 0
	d.publishedAt, d.responseValues, d.threadOpened, d.actualKey = nil, nil, false, nil
	d.actualStatus, d.pastEditWindow, d.restarted = nil, false, nil
	d.threadState, d.anchorID, d.chainLastID, d.republished, d.configOnly = "none", nil, nil, true, false
	d.loud, d.lateNote, d.state, d.attempts, d.firstFailed = pgtype.Bool{Bool: false, Valid: true}, false, "pending",
		0, nil
	d.errorClass, d.lastError, d.next, d.owner, d.until, d.updated = nil, nil, arg.Now, "", time.Time{}, arg.Now
	return 1, nil
}

func (f *fakeDB) MarkDeletedInMessenger(_ context.Context, arg dbgen.MarkDeletedInMessengerParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("MarkDeletedInMessenger"); err != nil {
		return 0, err
	}
	d := f.delivery(arg.ID)
	if endedRow(d) {
		return 0, nil
	}
	d.state, d.owner, d.until, d.updated = "deleted_in_messenger", "", time.Time{}, arg.Now
	return 1, nil
}

func (f *fakeDB) DropOnAttach(_ context.Context, arg dbgen.DropOnAttachParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DropOnAttach"); err != nil {
		return err
	}
	f.delivery(arg.DeliveryID).batchUntil = nil
	f.dropReplies(func(r *fakeReply) bool {
		return r.delivery == arg.DeliveryID && (arg.KeptBack || r.event != "attached" && r.event != "detached")
	})
	return nil
}

func (f *fakeDB) DropPendingReplies(_ context.Context, arg dbgen.DropPendingRepliesParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DropPendingReplies"); err != nil {
		return err
	}
	for _, r := range f.replies {
		if r.delivery == arg.DeliveryID && (r.state == "pending" || r.state == "collecting") {
			r.state, r.owner, r.until = "dropped", "", time.Time{}
		}
	}
	return nil
}

func (f *fakeDB) DropPageReplies(_ context.Context, arg dbgen.DropPageRepliesParams) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DropPageReplies"); err != nil {
		return nil, err
	}
	pages := []int64{}
	for _, r := range f.replies {
		if r.delivery == arg.DeliveryID && r.page != 0 && (r.state == "pending" || r.state == "collecting") {
			r.state, r.owner, r.until = "dropped", "", time.Time{}
			pages = append(pages, r.page)
		}
	}
	return pages, nil
}

func (f *fakeDB) SettleResolvedPublication(_ context.Context, arg dbgen.SettleResolvedPublicationParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SettleResolvedPublication"); err != nil {
		return err
	}
	d := f.delivery(arg.ID)
	if d.state != "pending" || d.publishedAt != nil || d.heldBy != 0 || d.heldMaintenance || d.storm != 0 {
		return nil
	}
	health := f.dests[d.dest].health
	// late_note = d.late_note OR coalesce(ds.health = 'healthy' AND d.last_error_class IN (...), false)
	waited := sqlIs(health == "healthy").and(sqlIn(d.errorClass, "retry_after", "transient"))
	late, err := notNull("late_note", sqlIs(d.lateNote).or(waited.coalesce(false)))
	if err != nil {
		return err
	}
	if health == "broken" {
		d.state = "withheld"
	}
	if waited.isTrue() {
		d.loud = pgtype.Bool{Bool: false, Valid: true}
	}
	d.lateNote, d.updated = late, arg.Now
	return nil
}

func (f *fakeDB) ClaimBrokenProbes(_ context.Context, arg dbgen.ClaimBrokenProbesParams) (
	[]dbgen.ClaimBrokenProbesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ClaimBrokenProbes"); err != nil {
		return nil, err
	}
	var due []*fakeDest
	for _, ds := range f.dests {
		if ds.health != "broken" || (ds.deleted && !f.pendingOf(ds.id)) {
			continue
		}
		waiting := ds.probeOnNext && (slices.ContainsFunc(f.deliveries, func(d *fakeDelivery) bool {
			return d.dest == ds.id && d.state == "pending" && d.heldBy == 0 && !d.heldMaintenance &&
				!d.next.After(arg.Due) &&
				(d.owner == "" || !d.until.After(arg.Now))
		}) || f.eventDue(ds.id, arg.Due, arg.Now))
		if waiting || (!ds.probeOnNext && !ds.nextProbe.After(arg.Due)) {
			due = append(due, ds)
		}
	}
	slices.SortFunc(due, func(a, b *fakeDest) int {
		if a.probeOnNext != b.probeOnNext {
			if a.probeOnNext {
				return 1
			}
			return -1
		}
		if !a.probeOnNext {
			if c := a.nextProbe.Compare(*b.nextProbe); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.id, b.id)
	})
	var out []dbgen.ClaimBrokenProbesRow
	for _, ds := range due {
		if len(out) == int(arg.Lim) {
			break
		}
		ds.nextProbe, ds.probeOnNext = at(arg.NextProbe), false
		out = append(out, dbgen.ClaimBrokenProbesRow{ID: ds.id, PublicID: ds.publicID, Name: ds.name, Type: ds.typ,
			ConnectionID: nullInt(ds.connection), TelegramChannelChatID: nullInt(ds.tgChannel), TelegramDiscussionChatID: nullInt(ds.tgGroup)})
	}
	return out, nil
}

func (f *fakeDB) LeaseOldestWaiting(_ context.Context, arg dbgen.LeaseOldestWaitingParams) (
	dbgen.LeaseOldestWaitingRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LeaseOldestWaiting"); err != nil {
		return dbgen.LeaseOldestWaitingRow{}, err
	}
	var oldest *fakeDelivery
	for _, d := range f.deliveries {
		if d.dest == arg.DestinationID && d.state == "pending" && d.heldBy == 0 && !d.heldMaintenance && (oldest == nil ||
			cmp.Or(d.next.Compare(oldest.next), cmp.Compare(d.id, oldest.id)) < 0) {
			oldest = d
		}
	}
	if oldest == nil {
		return dbgen.LeaseOldestWaitingRow{}, pgx.ErrNoRows
	}
	free := oldest.owner == "" || !oldest.until.After(arg.Now)
	if free {
		oldest.owner, oldest.until = arg.Owner, arg.LeaseUntil
		if g := f.groups[oldest.group]; oldest.publishedAt == nil && oldest.storm == 0 && g != nil {
			oldest.loud, oldest.lateNote = pgtype.Bool{Bool: g.status == "firing" &&
				slices.Contains(f.routes[g.route].loudEvents(), mentions.KindNewAlertGroup), Valid: true}, false
		}
	}
	return dbgen.LeaseOldestWaitingRow{ID: oldest.id, Free: free}, nil
}

func (f *fakeDB) MarkProbeOnNextDelivery(_ context.Context, arg dbgen.MarkProbeOnNextDeliveryParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("MarkProbeOnNextDelivery"); err != nil {
		return err
	}
	if ds := f.dests[arg.ID]; ds.health == "broken" {
		ds.probeOnNext, ds.nextProbe = true, nil
	}
	return nil
}

func (d *fakeDest) matchesTelegram(connection pgtype.Int8, channel, discussion int64) bool {
	return d.typ != delivery.TypeTelegram || nullInt(d.connection) == connection &&
		nullInt(d.tgChannel).Int64 == channel && nullInt(d.tgGroup).Int64 == discussion
}

func (f *fakeDB) BreakDestination(_ context.Context, arg dbgen.BreakDestinationParams) (dbgen.BreakDestinationRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("BreakDestination"); err != nil {
		return dbgen.BreakDestinationRow{}, err
	}
	ds := f.dests[arg.ID]
	if ds.health != "healthy" || !ds.matchesTelegram(arg.TelegramConnectionID, arg.TelegramChannel, arg.TelegramDiscussion) {
		return dbgen.BreakDestinationRow{}, pgx.ErrNoRows
	}
	ds.health, ds.brokenSince, ds.brokenCause, ds.brokenReason = "broken", at(arg.Now), &arg.Cause, &arg.Reason
	ds.nextProbe, ds.probeOnNext = at(arg.NextProbe), false
	return dbgen.BreakDestinationRow{PublicID: ds.publicID, Name: ds.name}, nil
}

func (f *fakeDB) UpdateBrokenReason(_ context.Context, arg dbgen.UpdateBrokenReasonParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("UpdateBrokenReason"); err != nil {
		return err
	}
	if ds := f.dests[arg.ID]; ds.health == "broken" && ds.matchesTelegram(arg.TelegramConnectionID, arg.TelegramChannel, arg.TelegramDiscussion) {
		ds.brokenReason = &arg.Reason
		if arg.Cause.Valid {
			ds.brokenCause = &arg.Cause.String
		}
	}
	return nil
}

func (f *fakeDB) ResetDestinationBudgets(_ context.Context, arg dbgen.ResetDestinationBudgetsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ResetDestinationBudgets"); err != nil {
		return err
	}
	for _, d := range f.deliveries {
		if d.dest == arg.DestinationID && d.state == "pending" {
			d.attempts, d.firstFailed = 0, nil
		}
	}
	for _, r := range f.replies {
		if r.dest == arg.DestinationID && (r.state == "pending" || r.state == "collecting") {
			r.attempts, r.firstFailed = 0, nil
		}
	}
	return nil
}

func (f *fakeDB) MarkDestinationHealthy(_ context.Context, arg dbgen.MarkDestinationHealthyParams) (
	dbgen.MarkDestinationHealthyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("MarkDestinationHealthy"); err != nil {
		return dbgen.MarkDestinationHealthyRow{}, err
	}
	ds := f.dests[arg.ID]
	if ds.health != "broken" || arg.CheckTelegram && !ds.matchesTelegram(arg.TelegramConnectionID, arg.TelegramChannel, arg.TelegramDiscussion) {
		return dbgen.MarkDestinationHealthyRow{}, pgx.ErrNoRows
	}
	since := *ds.brokenSince
	ds.health, ds.brokenSince, ds.brokenCause, ds.brokenReason, ds.nextProbe, ds.probeOnNext = "healthy", nil, nil,
		nil, nil, false
	return dbgen.MarkDestinationHealthyRow{PublicID: ds.publicID, Name: ds.name, WasBrokenSince: since,
		Deleted: ds.deleted}, nil
}

func (f *fakeDB) DropDueReplies(_ context.Context, arg dbgen.DropDueRepliesParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DropDueReplies"); err != nil {
		return err
	}
	for _, r := range f.replies {
		if r.dest == arg.DestinationID && (r.state == "pending" || r.state == "collecting") && !r.next.After(arg.Now) {
			r.state, r.owner, r.until = "dropped", "", time.Time{}
		}
	}
	return nil
}

// unpublished are the pending deliveries of a Destination never published there that no Storm holds, with whether
// their Alert Group is resolved.
func (f *fakeDB) unpublished(dest int64, f2 func(d *fakeDelivery, resolved bool)) {
	for _, d := range f.deliveries {
		if g := f.groups[d.group]; d.dest == dest && d.state == "pending" && d.publishedAt == nil && d.heldBy == 0 &&
			!d.heldMaintenance && d.storm == 0 && g != nil {
			f2(d, g.status == "resolved")
		}
	}
}

func (f *fakeDB) WithholdResolvedUnpublished(_ context.Context, arg dbgen.WithholdResolvedUnpublishedParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("WithholdResolvedUnpublished"); err != nil {
		return err
	}
	f.unpublished(arg.DestinationID, func(d *fakeDelivery, resolved bool) {
		if resolved {
			d.state, d.owner, d.until, d.updated = "withheld", "", time.Time{}, arg.Now
		}
	})
	return nil
}

func (f *fakeDB) RecoverUnpublished(_ context.Context, arg dbgen.RecoverUnpublishedParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecoverUnpublished"); err != nil {
		return err
	}
	f.unpublished(arg.DestinationID, func(d *fakeDelivery, resolved bool) {
		if !resolved {
			g := f.groups[d.group]
			d.loud = pgtype.Bool{Bool: g.status == "firing" &&
				slices.Contains(f.routes[g.route].loudEvents(), mentions.KindNewAlertGroup), Valid: true}
			d.lateNote, d.next, d.updated = false, arg.Now, arg.Now
		}
	})
	return nil
}

func (f *fakeDB) RecoverPublished(_ context.Context, arg dbgen.RecoverPublishedParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecoverPublished"); err != nil {
		return err
	}
	for _, d := range f.deliveries {
		if d.dest == arg.DestinationID && d.state == "pending" && d.publishedAt != nil && d.heldBy == 0 &&
			!d.heldMaintenance {
			d.next, d.updated = arg.Now, arg.Now
		}
	}
	return nil
}

func (f *fakeDB) ListDestinationHealth(_ context.Context, _ int64) ([]dbgen.ListDestinationHealthRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListDestinationHealth"); err != nil {
		return nil, err
	}
	var out []dbgen.ListDestinationHealthRow
	for _, ds := range f.dests {
		if !ds.deleted {
			out = append(out, dbgen.ListDestinationHealthRow{PublicID: ds.publicID, Health: ds.health})
		}
	}
	return out, nil
}

func (f *fakeDB) ListPendingGroups(_ context.Context, arg dbgen.ListPendingGroupsParams) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListPendingGroups"); err != nil {
		return nil, err
	}
	var out []string
	for _, d := range f.deliveries {
		if g := f.groups[d.group]; g != nil && d.dest == arg.DestinationID && d.state == "pending" &&
			!slices.Contains(out, g.publicID) {
			out = append(out, g.publicID)
		}
	}
	return out, nil
}

// The built-in Integration of the fake, which the synthetic Snapshots of Internal alerts belong to.
const builtinID = 100

func (f *fakeDB) FindBuiltinIntegration(context.Context, int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return builtinID, f.call("FindBuiltinIntegration")
}

func (f *fakeDB) InsertInternalBody(_ context.Context, arg idb.InsertInternalBodyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertInternalBody"); err != nil {
		return err
	}
	var w struct {
		Status string `json:"status"`
		Alerts []struct {
			Labels map[string]string `json:"labels"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(arg.Body, &w); err != nil {
		return err
	}
	labels := w.Alerts[0].Labels
	f.internal = append(f.internal, fakeInternal{status: w.Status, name: labels["alertname"], labels: labels})
	return nil
}

func (f *fakeDB) InsertInternalSnapshot(_ context.Context, arg idb.InsertInternalSnapshotParams) error {
	if arg.IntegrationID != builtinID {
		return errors.New("not the built-in integration")
	}
	return nil
}

func (f *fakeDB) NotifyInternalSnapshot(context.Context, idb.NotifyInternalSnapshotParams) error {
	return nil
}

func (f *fakeDB) ListOpenInternalAlerts(context.Context, idb.ListOpenInternalAlertsParams) (
	[]idb.ListOpenInternalAlertsRow, error) {
	return nil, nil
}

func (f *fakeDB) ListPendingInternalRaises(context.Context, int64) ([][]byte, error) { return nil, nil }

func (f *fakeDB) Notify(_ context.Context, h db.Hint) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("Notify"); err != nil {
		return err
	}
	f.hints = append(f.hints, h)
	return nil
}

// fakeTx is a transaction of the fake database, which is not transactional.
// fakeTx is a transaction of fakeBeginner, which counts the transactions it began until they end.
type fakeTx struct {
	pgx.Tx
	b    *fakeBeginner
	done *bool
}

func (t fakeTx) end() {
	if t.b != nil && !*t.done {
		*t.done = true
		t.b.open--
	}
}

func (fakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (t fakeTx) Commit(context.Context) error {
	t.end()
	if t.b != nil && t.b.onCommit != nil {
		after := t.b.onCommit
		t.b.onCommit = nil
		after()
	}
	return nil
}

func (t fakeTx) Rollback(context.Context) error { t.end(); return nil }

// fakeBeginner begins fake transactions; open is how many have not ended.
type fakeBeginner struct {
	err      error
	open     int
	onCommit func()
}

func (b *fakeBeginner) Begin(context.Context) (pgx.Tx, error) {
	if b.err != nil {
		return nil, b.err
	}
	b.open++
	return fakeTx{b: b, done: new(bool)}, nil
}

// env is delivery over the fake database: a Destination of each kind, a Route, the recording adapter and the worker,
// with manual clocks.
type env struct {
	db       *fakeDB
	begin    *fakeBeginner
	business *clock.Manual
	real     *clock.Manual
	store    *delivery.Store
	svc      *delivery.Service
	w        *delivery.Worker
	rec      *deliverytest.Recorder
	log      *bytes.Buffer
}

// The fixtures: Route 1 with Destinations 11 (mattermost through Connection 5) and 12 (webhook); Alert Group 21.
const (
	routeID = 1
	destMM  = 11
	destWH  = 12
	connID  = 5
	groupID = 21
)

func newEnv(t *testing.T) *env {
	t.Helper()
	f := newFakeDB()
	conn := int64(connID)
	f.dests[destMM] = &fakeDest{id: destMM, publicID: "DSAAAAAAAAAA11", name: "ops", typ: delivery.TypeMattermost,
		connection: &conn, health: "healthy", limit: 6, per: 60}
	f.dests[destWH] = &fakeDest{id: destWH, publicID: "DSAAAAAAAAAA12", name: "hook", typ: delivery.TypeWebhook,
		health: "healthy", limit: 600, per: 60}
	f.routes[routeID] = fakeRoute{language: "en", window: 60, publicID: "RTAAAAAAAAAAA1", name: "payments",
		threshold: 20}
	f.routeDests[routeID] = []int64{destMM}
	f.groups[groupID] = &fakeGroup{id: groupID, publicID: "AGAAAAAAAAAA21", number: 7, title: "disk full",
		status: "firing", route: routeID, created: business0}
	e := &env{db: f, begin: &fakeBeginner{}, business: clock.NewManual(business0), real: clock.NewManual(real0),
		rec: &deliverytest.Recorder{}, log: &bytes.Buffer{}}
	e.rec.Clock = e.business
	e.store = delivery.NewTestStore(e.begin, f)
	logger := logging.New(e.log, logging.LevelInfo)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business, Log: logger,
		Renderer: stubRenderer{}})
	// One attempt at a time: the fake database, its transactions and the recorder's scripts, which answer in the order
	// of the calls, are not made for attempts at once (TestFlight*, TestIntegrationConcurrentAttempts test those).
	e.w = &delivery.Worker{Concurrency: 1, Store: e.store, Lease: db.Lease{Owner: "r1", Duration: delivery.Lease,
		Clocks: clock.Clocks{Business: e.business, Real: e.real}},
		Organizations: func(context.Context) ([]int64, error) { return []int64{orgID}, nil },
		Adapters:      delivery.Adapters{delivery.TypeMattermost: e.rec, delivery.TypeWebhook: e.rec}, Log: logger,
		Renderer: stubRenderer{}}
	return e
}

// breakDest makes a Destination Broken as unavailable since now, with its probe due after
// delivery.broken_probe_interval, as the outcome rules do.
func (e *env) breakDest(id int64, reason string) {
	ds := e.db.dests[id]
	cause := "unavailable"
	ds.health, ds.brokenSince, ds.brokenCause, ds.brokenReason = "broken", at(e.business.Now()), &cause, &reason
	ds.nextProbe = at(e.business.Now().Add(delivery.BrokenProbeInterval))
}

// group is the Alert Group of the fixtures in a status, as the dispatcher hands it over.
func (e *env) group(status groups.Status, title string) *groups.Group {
	g := e.db.groups[groupID]
	g.status, g.title = string(status), title
	return &groups.Group{ID: groupID, PublicID: g.publicID, Number: g.number, RouteID: routeID, Title: title,
		Status: status, Urgent: g.urgent}
}

// enqueue renders the Alert Group with the events, as the dispatcher's re-render step does.
func (e *env) enqueue(t *testing.T, g *groups.Group, actor groups.Actor, events ...groups.Recorded) {
	t.Helper()
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: actor, Events: events,
		Released: releasedOf(g, events)}); err != nil {
		t.Fatal(err)
	}
}

// round runs one round of the worker.
func (e *env) round(t *testing.T) time.Duration {
	t.Helper()
	next, err := e.w.Round(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func (e *env) only(t *testing.T) *fakeDelivery {
	t.Helper()
	if len(e.db.deliveries) != 1 {
		t.Fatalf("deliveries %d", len(e.db.deliveries))
	}
	return e.db.deliveries[0]
}

func created() groups.Recorded {
	return groups.Recorded{Seq: 1, Event: groups.EventCreated, Loudness: groups.Loud,
		Mentions: []groups.Mention{groups.MentionNewAlertGroup}, Fingerprints: []string{"fp1"}}
}

func scrape(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(func() bool { return true }).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
		http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

// TestPublishAndCollapse is C-11.FR-1 and AC-1: a new Alert Group is one Loud Publication with new_alert_group, in
// the delivery client class, recorded as a publication delivery event; an Acknowledge while the call is pending
// collapses into the next call, an edit carrying the newest Desired state; then the delivery is delivered and the
// latency from the Snapshot's receipt is observed.
func TestPublishAndCollapse(t *testing.T) {
	e := newEnv(t)
	received := business0.Add(-2 * time.Second)
	g := e.group(groups.StatusFiring, "disk full")
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Events: []groups.Recorded{created()}, ReceivedAt: &received}); err != nil {
		t.Fatal(err)
	}
	d := e.only(t)
	if d.version != 1 || !d.loud.Bool || d.state != "pending" || !d.receivedAt.Equal(received) || e.db.notified != 1 {
		t.Fatalf("delivery %+v", d)
	}
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "p1",
		MessageURL: "https://chat.example.org/p1"}, Then: func() {
		e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System,
			groups.Recorded{Seq: 2, Event: groups.EventAcknowledged, Loudness: groups.Quiet})
	}})
	e.business.Advance(time.Second)
	e.round(t)
	if len(e.rec.Calls()) != 1 || e.only(t).state != "pending" {
		t.Fatalf("after the publication %+v", e.rec.Calls())
	}
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 2 || calls[0].Method != deliverytest.MethodPublish || calls[1].Method != deliverytest.MethodUpdate {
		t.Fatalf("calls %+v", calls)
	}
	if c := calls[0]; c.Loudness != groups.Loud || !slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup}) ||
		c.Class != "delivery" || !strings.Contains(textOf(c), "#7 disk full") || len(c.Message.Buttons) != 3 {
		t.Errorf("publication %+v", c)
	}
	if c := calls[1]; c.MessageID != "p1" || c.Loudness != groups.Quiet || len(c.Mentions) != 0 ||
		!strings.Contains(textOf(c), "Acknowledged") || c.Message.Buttons[0].Command != "unacknowledge" {
		t.Errorf("update %+v", c)
	}
	for _, c := range calls {
		if c.Links != (outbound.Links{Destination: destMM, AlertGroup: groupID}) {
			t.Errorf("the links of the %s: %+v", c.Method, c.Links)
		}
	}
	if d.state != "delivered" || d.actualVersion != 2 || *d.messageID != "p1" || *d.messageURL !=
		"https://chat.example.org/p1" || d.publications != 1 || d.publishedAt == nil || d.started == nil ||
		d.receivedAt != nil {
		t.Errorf("delivered %+v", d)
	}
	if len(e.db.events) != 1 || e.db.events[0].Kind != "publication" || e.db.events[0].Loudness != "loud" ||
		!slices.Equal(e.db.events[0].Mentions, []string{"new_alert_group"}) || e.db.events[0].AlertGroupID.Int64 !=
		groupID || !strings.HasPrefix(e.db.events[0].PublicID, "DE") {
		t.Errorf("events %+v", e.db.events)
	}
	out := scrape(t)
	for _, want := range []string{
		`muster_delivery_attempts_total{destination="DSAAAAAAAAAA11",kind="publication",outcome="delivered"}`,
		`muster_delivery_attempts_total{destination="DSAAAAAAAAAA11",kind="update",outcome="delivered"}`,
		`muster_delivery_latency_seconds_bucket{destination="DSAAAAAAAAAA11",le="3"}`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
	if !strings.Contains(e.log.String(), `"event":"delivery_attempt"`) || !strings.Contains(e.log.String(),
		`"group":"#7"`) || !strings.Contains(e.log.String(), `"outcome":"delivered"`) {
		t.Errorf("log %s", e.log)
	}
	// Nothing left: the next round calls nothing.
	e.round(t)
	if len(e.rec.Calls()) != 2 {
		t.Errorf("calls after %d", len(e.rec.Calls()))
	}
}

// TestNotModified is C-11.FR-1: a delivery whose actual hash equals the desired hash makes no call; an answer "not
// modified" is delivered.
func TestNotModified(t *testing.T) {
	e := newEnv(t)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.round(t)
	d := e.only(t)
	// Same message: no new version, no call.
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System,
		groups.Recorded{Seq: 2, Event: groups.EventAlertResolved, Loudness: groups.Quiet})
	if d.version != 1 {
		t.Errorf("version %d", d.version)
	}
	// A pending row whose actual message already matches: marked delivered without a call.
	d.state = "pending"
	e.round(t)
	if d.state != "delivered" || len(e.rec.Calls()) != 1 {
		t.Errorf("matching = %s, %d calls", d.state, len(e.rec.Calls()))
	}
	e.rec.Script(deliverytest.MethodUpdate, deliverytest.NotModified())
	e.enqueue(t, e.group(groups.StatusFiring, "b"), groups.System,
		groups.Recorded{Seq: 3, Event: groups.EventAnnotationsChanged, Loudness: groups.Quiet})
	e.round(t)
	if d.state != "delivered" || d.attempts != 0 || e.rec.Count(deliverytest.MethodUpdate) != 1 {
		t.Errorf("not modified = %+v", d)
	}
}

// TestUrgentFirst is C-11.FR-3: Urgent deliveries are claimed first, but never pass a limiter.
func TestUrgentFirst(t *testing.T) {
	e := newEnv(t)
	for i := range int64(5) {
		gid := groupID + i
		e.db.groups[gid] = &fakeGroup{id: gid, publicID: "AGAAAAAAAAAA" + string(rune('A'+i)) + "A", number: 10 + i,
			title: "g", status: "firing", route: routeID, urgent: i == 3}
		e.enqueue(t, &groups.Group{ID: gid, Number: 10 + i, RouteID: routeID, Title: "g", Status: groups.StatusFiring,
			Urgent: i == 3}, groups.System, created())
		e.business.Advance(time.Millisecond)
	}
	e.db.dests[destMM].limit = 2
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 2 || !strings.HasPrefix(textOf(calls[0]), "#13 ") {
		t.Fatalf("calls %+v", calls)
	}
	waiting := 0
	for _, d := range e.db.deliveries {
		if d.state == "pending" {
			waiting++
			if !d.next.After(e.business.Now()) {
				t.Errorf("a waiting delivery is due at %v", d.next)
			}
		}
	}
	if waiting != 3 {
		t.Errorf("waiting %d", waiting)
	}
}

// TestConfigurationEditsLast is C-11.FR-3 and FR-15: an edit of a published Root message that a change of
// configuration alone made is claimed after the Publication of a new Alert Group and the edits of Alerts, of the same
// urgency, and takes the tokens they leave; a re-render on top of a pending edit of Alerts keeps that edit's place, and
// an edit of Alerts on top of a pending re-render takes it. With a batch of one, the claim alone decides the order.
func TestConfigurationEditsLast(t *testing.T) {
	for _, batch := range []int32{0, 1} {
		t.Run(fmt.Sprintf("batch %d", batch), func(t *testing.T) { configurationEditsLast(t, batch) })
	}
}

func configurationEditsLast(t *testing.T, batch int32) {
	e := newEnv(t)
	e.w.Batch = batch
	group := func(i int64, title string) *groups.Group {
		gid := groupID + i
		if e.db.groups[gid] == nil {
			e.db.groups[gid] = &fakeGroup{id: gid, publicID: fmt.Sprintf("AGAAAAAAAAAA%dB", i),
				number: 10 + i, status: "firing", route: routeID, created: e.business.Now()}
		}
		e.db.groups[gid].title = title
		return &groups.Group{ID: gid, PublicID: e.db.groups[gid].publicID, Number: 10 + i, RouteID: routeID,
			Title: title, Status: groups.StatusFiring}
	}
	render := func(r groups.Rendering) {
		t.Helper()
		if err := e.svc.Enqueue(t.Context(), nil, r); err != nil {
			t.Fatal(err)
		}
		e.business.Advance(time.Millisecond)
	}
	annotated := groups.Recorded{Seq: 2, Event: groups.EventAnnotationsChanged, Loudness: groups.Quiet}
	for i := range int64(4) {
		render(groups.Rendering{Group: group(i, "g"), Actor: groups.System, Events: []groups.Recorded{created()}})
	}
	e.round(t)
	if len(e.rec.Calls()) != 4 {
		t.Fatalf("publications %+v", e.rec.Calls())
	}
	for i := range int64(3) {
		render(groups.Rendering{Group: group(i, "renamed"), Actor: groups.System, Configuration: true})
	}
	render(groups.Rendering{Group: group(1, "annotated"), Actor: groups.System, Events: []groups.Recorded{annotated}})
	render(groups.Rendering{Group: group(3, "annotated"), Actor: groups.System, Events: []groups.Recorded{annotated}})
	render(groups.Rendering{Group: group(3, "annotated, renamed"), Actor: groups.System, Configuration: true})
	render(groups.Rendering{Group: group(4, "new"), Actor: groups.System, Events: []groups.Recorded{created()}})
	for i, want := range []bool{true, false, true, false, false} {
		if d := e.db.deliveries[i]; d.configOnly != want || d.state != "pending" {
			t.Errorf("delivery of #%d: configuration only %v, %s; want %v", 10+i, d.configOnly, d.state, want)
		}
	}
	e.db.dests[destMM].limit = 3
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.round(t)
	calls := e.rec.Calls()[4:]
	var first []string
	for _, c := range calls {
		first = append(first, c.Method+" "+strings.Fields(textOf(c))[0])
	}
	slices.Sort(first)
	if want := []string{deliverytest.MethodPublish + " #14", deliverytest.MethodUpdate + " #11",
		deliverytest.MethodUpdate + " #13"}; !slices.Equal(first, want) {
		t.Fatalf("first calls %q, want %q", first, want)
	}
	// Denied a token, or skipped for the round once the limiter of their Destination refused one.
	for _, i := range []int{0, 2} {
		if d := e.db.deliveries[i]; d.state != "pending" || !d.configOnly {
			t.Errorf("the re-render of #%d: %s, configuration only %v, due %v", 10+i, d.state, d.configOnly, d.next)
		}
	}
	e.business.Advance(time.Minute)
	e.round(t)
	for i, d := range e.db.deliveries {
		if d.state != "delivered" {
			t.Errorf("delivery of #%d: %s", 10+i, d.state)
		}
	}
	if n := len(e.rec.Calls()); n != 9 {
		t.Errorf("calls %d, want 9", n)
	}
}

// TestRepliesBeforeConfigurationEdits is C-11.FR-3 and FR-4: within a Destination's buckets the round attempts the
// Urgent work first, its configuration edits included, then the other deliveries that are not configuration only,
// then the Thread replies, then the other configuration edits. With three tokens, the Urgent configuration edit takes
// the first, ahead of the edit of new Alerts of an Alert Group that is not Urgent and its alerts_added reply, which
// take the next two; the reply of the Urgent Alert Group and the configuration edit that is not Urgent take the tokens
// after them, in this order. With a batch of one, the round alone decides the order.
func TestRepliesBeforeConfigurationEdits(t *testing.T) {
	for _, batch := range []int32{0, 1} {
		t.Run(fmt.Sprintf("batch %d", batch), func(t *testing.T) { repliesBeforeConfigurationEdits(t, batch) })
	}
}

func repliesBeforeConfigurationEdits(t *testing.T, batch int32) {
	e := newEnv(t)
	e.w.Batch = batch
	e.db.dests[destMM].limit = 600
	group := func(i int64, title string) *groups.Group {
		gid := groupID + i
		if e.db.groups[gid] == nil {
			e.db.groups[gid] = &fakeGroup{id: gid, publicID: fmt.Sprintf("AGAAAAAAAAAA%dC", i),
				number: 10 + i, status: "firing", route: routeID, created: e.business.Now(), urgent: i == 2}
		}
		e.db.groups[gid].title = title
		return &groups.Group{ID: gid, PublicID: e.db.groups[gid].publicID, Number: 10 + i, RouteID: routeID,
			Title: title, Status: groups.StatusFiring, Urgent: i == 2}
	}
	render := func(r groups.Rendering) {
		t.Helper()
		if err := e.svc.Enqueue(t.Context(), nil, r); err != nil {
			t.Fatal(err)
		}
		e.business.Advance(time.Millisecond)
	}
	// #10 and #11 are not urgent, #12 is Urgent.
	for i := range int64(3) {
		render(groups.Rendering{Group: group(i, "g"), Actor: groups.System, Events: []groups.Recorded{created()}})
	}
	e.round(t)
	if len(e.rec.Calls()) != 3 {
		t.Fatalf("publications %+v", e.rec.Calls())
	}
	e.rec.Reset()
	// A re-render of #10 and #12; new Alerts in #11, which change its Root message, and in #12, which leave its Root
	// message as the re-render made it.
	render(groups.Rendering{Group: group(0, "renamed"), Actor: groups.System, Configuration: true})
	render(groups.Rendering{Group: group(2, "renamed"), Actor: groups.System, Configuration: true})
	render(groups.Rendering{Group: group(1, "more alerts"), Actor: groups.System,
		Events: []groups.Recorded{alertsAdded(2, groups.StatusFiring, "fp11")}})
	render(groups.Rendering{Group: group(2, "renamed"), Actor: groups.System,
		Events: []groups.Recorded{alertsAdded(2, groups.StatusFiring, "fp12")}})
	for i, want := range []bool{true, false, true} {
		if d := e.db.deliveries[i]; d.configOnly != want || d.state != "pending" {
			t.Fatalf("delivery of #%d: configuration only %v, %s; want %v", 10+i, d.configOnly, d.state, want)
		}
	}
	calls := func() []string {
		var out []string
		for _, c := range e.rec.Calls() {
			out = append(out, c.Method+" "+strings.Fields(textOf(c))[0])
		}
		return out
	}
	e.db.dests[destMM].limit = 3
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.round(t)
	if want := []string{deliverytest.MethodUpdate + " #12", deliverytest.MethodUpdate + " #11",
		deliverytest.MethodReply + " #11"}; !slices.Equal(calls(), want) {
		t.Fatalf("first calls %q, want %q", calls(), want)
	}
	// Skipped for the round once the limiter of its Destination refused a reply.
	if d := e.db.deliveries[0]; d.state != "pending" || !d.configOnly {
		t.Errorf("the re-render of #10: %s, configuration only %v, due %v", d.state, d.configOnly, d.next)
	}
	e.business.Advance(time.Minute)
	e.round(t)
	if want := []string{deliverytest.MethodUpdate + " #12", deliverytest.MethodUpdate + " #11",
		deliverytest.MethodReply + " #11", deliverytest.MethodReply + " #12",
		deliverytest.MethodUpdate + " #10"}; !slices.Equal(calls(), want) {
		t.Fatalf("calls %q, want %q", calls(), want)
	}
	for i, d := range e.db.deliveries {
		if d.state != "delivered" || d.configOnly {
			t.Errorf("delivery of #%d: %s, configuration only %v", 10+i, d.state, d.configOnly)
		}
	}
}

// TestRepliesEarliestFirst: a round sends the due Thread replies of one claimed batch earliest first, whatever order the
// claim returns them in; here the replies queued later are due first.
func TestRepliesEarliestFirst(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit = 600
	for i := range 3 {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, created())
	}
	e.round(t)
	for i := range 3 {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, alertsAdded(2, groups.StatusFiring, fmt.Sprintf("fp%d", i)))
	}
	rs := e.db.replies
	if len(rs) != 3 || rs[0].id >= rs[1].id || rs[1].id >= rs[2].id {
		t.Fatalf("replies %+v", rs)
	}
	now := e.business.Now()
	rs[0].next, rs[1].next, rs[2].next = now, now.Add(-2*time.Minute), now.Add(-time.Minute)
	e.rec.Reset()
	e.round(t)
	var sent []string
	for _, c := range e.rec.Calls() {
		if c.Method == deliverytest.MethodReply {
			sent = append(sent, strings.Fields(textOf(c))[0])
		}
	}
	if want := []string{"#1001", "#1002", "#1000"}; !slices.Equal(sent, want) {
		t.Errorf("replies sent %q, want %q", sent, want)
	}
}

// TestConfigurationPassOneBatch is C-11.FR-3 for a large re-render, with the business clock moving 10 ms a token as on
// a running replica: a Publication that comes due while 200 configuration edits are attempted goes out within one batch
// of them, and every edit still goes out in the same round.
func TestConfigurationPassOneBatch(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	const n = 200
	rerendered(t, e, n)
	takes, injected := 0, -1
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(10 * time.Millisecond)
		if takes == 25 {
			injected = len(e.rec.Calls())
			e.enqueue(t, newGroup(e, n, "new"), groups.System, created())
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	calls := e.rec.Calls()
	published := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish
	})
	if injected < 0 || published < 0 {
		t.Fatalf("the Publication did not go out in the round (injected after %d of %d calls)", injected, len(calls))
	}
	if published-injected > int(delivery.Batch) {
		t.Fatalf("the Publication went out after %d edits of the re-render", published-injected)
	}
	if u := e.rec.Count(deliverytest.MethodUpdate); u != n {
		t.Errorf("%d edits of the re-render in the round, want %d", u, n)
	}
}

// TestReplyDuringConfigurationPass is C-11.FR-3 and FR-4 for a large re-render, with the business clock moving 10 ms a
// token as on a running replica: a Thread reply that comes due while 200 configuration edits are attempted goes out
// within one batch of them, as the round claims one batch of the other ranks, due now, between two batches of the
// configuration edits.
func TestReplyDuringConfigurationPass(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	const n = 200
	rerendered(t, e, n)
	withinOneBatch(t, e, "the Thread reply", func() {
		e.enqueue(t, newGroup(e, 0, "renamed"), groups.System, alertsAdded(2, groups.StatusFiring, "fp-new"))
	}, func(c deliverytest.Call) bool { return c.Method == deliverytest.MethodReply })
	if u := e.rec.Count(deliverytest.MethodUpdate); u != n {
		t.Errorf("%d edits of the re-render in the round, want %d", u, n)
	}
}

// TestConfigurationPassOncePerRound is C-11.FR-3 for a large re-render that the limiter holds back, with the business
// clock moving 50 ms a token: an edit denied a token is due again within the round, but a round attempts each edit of
// the re-render at most once and ends; the next rounds send every edit as the tokens come.
func TestConfigurationPassOncePerRound(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	const n = 50
	rerendered(t, e, n)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := 0
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(50 * time.Millisecond)
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	if takes > n {
		t.Fatalf("%d attempts of %d edits in one round", takes, n)
	}
	for i := 0; e.rec.Count(deliverytest.MethodUpdate) < n; i++ {
		if i == 2*n {
			t.Fatalf("%d of %d edits after %d rounds", e.rec.Count(deliverytest.MethodUpdate), n, i)
		}
		e.business.Advance(time.Second + delivery.TokenMargin)
		e.round(t)
	}
}

// newGroup is the Alert Group i of a large set, not Urgent, on Route 1.
func newGroup(e *env, i int, title string) *groups.Group {
	return newGroupOf(e, i, title, false)
}

// newGroupOf is the Alert Group i of a large set on Route 1, Urgent or not.
func newGroupOf(e *env, i int, title string, urgent bool) *groups.Group {
	gid := groupID + 1000 + int64(i)
	if e.db.groups[gid] == nil {
		e.db.groups[gid] = &fakeGroup{id: gid, publicID: fmt.Sprintf("AG%012d", 1000+i), number: 1000 + int64(i),
			status: "firing", route: routeID, created: e.business.Now(), urgent: urgent}
	}
	e.db.groups[gid].title = title
	return &groups.Group{ID: gid, PublicID: e.db.groups[gid].publicID, Number: 1000 + int64(i), RouteID: routeID,
		Title: title, Status: groups.StatusFiring, Urgent: urgent}
}

// urgentWithinOneBatch runs one round with the business clock moving 10 ms a token, as on a running replica, and the
// Publication of a new Urgent Alert Group queued at the 25th token, and checks that it goes out within one batch of
// the calls before it.
func urgentWithinOneBatch(t *testing.T, e *env, n int) {
	t.Helper()
	withinOneBatch(t, e, "the Urgent Publication", func() {
		e.enqueue(t, newGroupOf(e, n, "urgent", true), groups.System, created())
	}, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent")
	})
}

// withinOneBatch runs one round with the business clock moving 10 ms a token, as on a running replica, queues what
// inject queues at the 25th token, and checks that the call that match finds goes out within one batch of the calls
// before it.
func withinOneBatch(t *testing.T, e *env, what string, inject func(), match func(deliverytest.Call) bool) {
	t.Helper()
	takes, injected := 0, -1
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(10 * time.Millisecond)
		if takes == 25 {
			injected = len(e.rec.Calls())
			inject()
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	calls := e.rec.Calls()
	at := slices.IndexFunc(calls, match)
	if injected < 0 || at < 0 {
		t.Fatalf("%s did not go out in the round (injected after %d of %d calls)", what, injected, len(calls))
	}
	if at-injected > int(delivery.Batch) {
		t.Fatalf("%s went out after %d calls", what, at-injected)
	}
}

// TestUrgentConfigurationEditDuringPublications is C-11.FR-3: an edit of an Urgent Root message that a change of
// configuration alone made, queued while 200 Publications that are not Urgent are attempted, goes out within one batch
// of them.
func TestUrgentConfigurationEditDuringPublications(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	r := e.db.routes[routeID]
	r.threshold = 1_000_000
	e.db.routes[routeID] = r
	const n = 200
	e.enqueue(t, newGroupOf(e, n, "urgent", true), groups.System, created())
	e.round(t)
	if p := e.rec.Count(deliverytest.MethodPublish); p != 1 {
		t.Fatalf("%d publications of the Urgent Alert Group", p)
	}
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, created())
	}
	withinOneBatch(t, e, "the Urgent configuration edit", func() {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e, n, "urgent renamed", true),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
		if d := e.db.deliveries[0]; !d.urgent || !d.configOnly || d.state != "pending" {
			t.Fatalf("the re-render of the Urgent Alert Group: urgent %v, configuration only %v, %s", d.urgent,
				d.configOnly, d.state)
		}
	}, func(c deliverytest.Call) bool { return c.Method == deliverytest.MethodUpdate })
	if p, u := e.rec.Count(deliverytest.MethodPublish), e.rec.Count(deliverytest.MethodUpdate); p != n || u != 1 {
		t.Errorf("%d publications and %d edits in the round, want %d and 1", p, u, n)
	}
}

// TestUrgentPublicationDuringPublications is C-11.FR-3: an Urgent Publication that comes due while 200 Publications
// that are not Urgent are attempted goes out within one batch of them.
func TestUrgentPublicationDuringPublications(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	r := e.db.routes[routeID]
	r.threshold = 1_000_000
	e.db.routes[routeID] = r
	const n = 200
	for i := range n {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, created())
	}
	urgentWithinOneBatch(t, e, n)
	if p := e.rec.Count(deliverytest.MethodPublish); p != n+1 {
		t.Errorf("%d publications in the round, want %d", p, n+1)
	}
}

// TestUrgentPublicationDuringReplies is C-11.FR-3 and FR-4: an Urgent Publication that comes due while 200 Thread
// replies are attempted goes out within one batch of them.
func TestUrgentPublicationDuringReplies(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	r := e.db.routes[routeID]
	r.threshold = 1_000_000
	e.db.routes[routeID] = r
	const n = 200
	for i := range n {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	// New Alerts that leave every Root message as it is: only their Thread replies are due.
	for i := range n {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, alertsAdded(2, groups.StatusFiring, fmt.Sprintf("fp%d", i)))
	}
	if d := slices.IndexFunc(e.db.deliveries, func(d *fakeDelivery) bool { return d.state == "pending" }); d >= 0 {
		t.Fatalf("a delivery is pending before the replies: %+v", e.db.deliveries[d])
	}
	urgentWithinOneBatch(t, e, n)
	if r := len(e.replies()); r != n {
		t.Errorf("%d replies in the round, want %d", r, n)
	}
}

// rerendered publishes n Alert Groups on Route 1, then re-renders them by a change of configuration.
func rerendered(t *testing.T, e *env, n int) {
	t.Helper()
	// No Storm holds them.
	r := e.db.routes[routeID]
	r.threshold = 1_000_000
	e.db.routes[routeID] = r
	for i := range n {
		e.enqueue(t, newGroup(e, i, "g"), groups.System, created())
	}
	e.round(t)
	if p := e.rec.Count(deliverytest.MethodPublish); p != n {
		t.Fatalf("%d of %d published", p, n)
	}
	e.rec.Reset()
	for i := range n {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroup(e, i, "renamed"),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRecordOutcomes: a RetryAfter waits exactly as asked, leaves attempts untouched and, since the messenger did not
// take the Publication, clears its start; the other outcomes have their rules in outcomes_test.go.
func TestRecordOutcomes(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit = 600
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	d := e.only(t)
	e.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(7*time.Second, delivery.ScopeDestination))
	e.round(t)
	if d.state != "pending" || !d.next.Equal(business0.Add(7*time.Second+delivery.TokenMargin)) || d.attempts != 0 ||
		*d.errorClass != "retry_after" || d.messageID != nil || d.started != nil || len(e.db.events) != 0 {
		t.Errorf("retry after %+v", d)
	}
	if b := e.db.buckets[bucketKey{"destination", destMM}]; b.tokens != 1 || !b.refilled.Equal(business0.Add(7*time.Second)) {
		t.Errorf("bucket %+v", b)
	}
	if !strings.Contains(e.log.String(), `"retry_after_ms":7000`) {
		t.Errorf("log %s", e.log)
	}
}

// TestLeaseLost is C-11.FR-15: a row whose lease went to another replica is not worked, and an outcome recorded
// after its lease was lost changes nothing; a row whose lease ran out is claimed again.
func TestLeaseLost(t *testing.T) {
	e := newEnv(t)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	d := e.only(t)
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK}, Then: func() {
		d.owner = "r2"
	}})
	e.round(t)
	if d.messageID != nil || d.state != "pending" || len(e.db.events) != 0 {
		t.Errorf("recorded without the lease %+v", d)
	}
	// r2 holds it until its lease runs out on the real clock.
	d.until = real0.Add(delivery.Lease)
	e.round(t)
	if len(e.rec.Calls()) != 1 {
		t.Errorf("claimed a held row: %d calls", len(e.rec.Calls()))
	}
	e.real.Advance(delivery.Lease)
	e.round(t)
	if len(e.rec.Calls()) != 2 || d.state != "delivered" || d.publications != 1 {
		t.Errorf("after the lease ran out %+v", d)
	}
	// A claimed row whose lease runs out before the attempt is not called: any replica claims it again.
	d.state, d.version = "pending", 2
	d.hash = []byte("v2")
	e.db.before["GetLeasedDelivery"] = func() { e.db.deliveries[0].until = e.real.Now() }
	e.round(t)
	if len(e.rec.Calls()) != 2 || d.owner == "" {
		t.Errorf("called after the lease ran out: %d calls", len(e.rec.Calls()))
	}
	e.round(t)
	if len(e.rec.Calls()) != 3 || d.state != "delivered" {
		t.Errorf("claimed again: %d calls, %s", len(e.rec.Calls()), d.state)
	}
	// A claimed row that another replica took before the attempt is skipped.
	e.db.before["GetLeasedDelivery"] = func() { e.db.deliveries[0].owner = "r3" }
	d.state, d.version, d.hash = "pending", 3, []byte("v3")
	e.round(t)
	if len(e.rec.Calls()) != 3 {
		t.Errorf("worked a row of another replica")
	}
}

// TestWorkerFailures: a failed query is logged as delivery_work_failed and the row waits for its lease; a failed claim
// or wait fails the round.
func TestWorkerFailures(t *testing.T) {
	for _, q := range []string{"GetLeasedDelivery", "MarkDelivered", "TakeTokens", "EnsureBuckets", "RenewDeliveryLease",
		"RescheduleDelivery", "StartPublication", "RecordDelivered", "InsertDeliveryEvent", "RecordDeliveryRetry",
		"HoldBucket", "GetPublicationState"} {
		t.Run(q, func(t *testing.T) {
			e := newEnv(t)
			e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
			d := e.only(t)
			switch q {
			case "GetPublicationState":
				d.started = at(business0)
			case "MarkDelivered":
				d.actualHash = d.hash
			case "RescheduleDelivery":
				e.db.dests[destMM].limit = 1
				e.db.buckets[bucketKey{"destination", destMM}] = &fakeBucket{tokens: 0, refilled: business0}
			case "RecordDeliveryRetry":
				e.rec.Script(deliverytest.MethodPublish, deliverytest.Failure(delivery.OutcomeTransient, "x"))
			case "HoldBucket":
				e.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(time.Second, delivery.ScopeDestination))
			}
			e.db.fail[q] = errBoom
			e.round(t)
			if !strings.Contains(e.log.String(), `"event":"delivery_work_failed"`) ||
				!strings.Contains(e.log.String(), `"work":"delivery"`) {
				t.Errorf("log %s", e.log)
			}
		})
	}
	e := newEnv(t)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.only(t).payload = []byte("not json")
	e.round(t)
	if !strings.Contains(e.log.String(), "read the desired message") {
		t.Errorf("an unreadable payload %s", e.log)
	}
	e.begin.err = errBoom
	if _, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("a failed claim = %v", err)
	}
	e.begin.err = nil
	e.db.fail["NextDeliveryWork"] = errBoom
	if _, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("a failed wait = %v", err)
	}
	e.w.Organizations = func(context.Context) ([]int64, error) { return nil, errBoom }
	if _, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("no organizations = %v", err)
	}
}

// TestNextAndRun: the worker waits until the earliest due time on the business clock or the end of a held lease on the
// real clock, at most delivery.MaxWait; it runs rounds until its context ends, woken at once by Wake, and backs off after a
// failed round.
func TestNextAndRun(t *testing.T) {
	e := newEnv(t)
	if n := e.round(t); n != delivery.MaxWait {
		t.Errorf("idle wait %v", n)
	}
	e.w.MaxWait, e.w.Batch = time.Minute, 1
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(9*time.Second, delivery.ScopeDestination))
	if n := e.round(t); n != 9*time.Second+delivery.TokenMargin {
		t.Errorf("wait for the retry %v", n)
	}
	d := e.only(t)
	d.owner, d.until = "r2", real0.Add(4*time.Second)
	if n := e.round(t); n != 4*time.Second {
		t.Errorf("wait for the lease %v", n)
	}
	var waits []time.Duration
	ctx, cancel := context.WithCancel(t.Context())
	e.w.Wait = func(_ context.Context, d time.Duration, wake <-chan struct{}) {
		waits = append(waits, d)
		if len(waits) == 1 {
			e.db.fail["NextDeliveryWork"] = errBoom
		}
		if len(waits) == 2 {
			delete(e.db.fail, "NextDeliveryWork")
			e.w.Wake()
			e.w.Wake()
			<-wake
		}
		if len(waits) == 3 {
			cancel()
		}
	}
	e.w.Run(ctx)
	if len(waits) != 3 || waits[0] != 4*time.Second || waits[1] < delivery.FailureBackoff/2 || waits[2] != 4*time.Second {
		t.Errorf("waits %v", waits)
	}
	// The real wait ends with its context, a wake or the time.
	w := &delivery.Worker{}
	w.Wake()
	done := make(chan struct{})
	go func() {
		delivery.WaitReal(t.Context(), time.Hour, w.WakeChannel())
		delivery.WaitReal(t.Context(), time.Millisecond, make(chan struct{}))
		cctx, ccancel := context.WithCancel(t.Context())
		ccancel()
		delivery.WaitReal(cctx, time.Hour, make(chan struct{}))
		close(done)
	}()
	<-done
	if wait, batch := w.Defaults(); wait != delivery.MaxWait || batch != delivery.Batch {
		t.Error("defaults")
	}
}

// TestNextBehindLeasedFirstRows: when the first row of a queue is leased, as by another replica, the worker reads the
// work behind it (NextLeasedWork) and waits for its free work or the earliest lease before that, unless free work is
// due now already; a failed read fails the round.
func TestNextBehindLeasedFirstRows(t *testing.T) {
	e := newEnv(t)
	e.w.MaxWait = time.Hour
	published := at(business0.Add(-time.Hour))
	add := func(dest int64, next time.Time, until time.Time) *fakeDelivery {
		d := &fakeDelivery{id: e.db.id(), dest: dest, group: groupID, state: "pending", next: next,
			publishedAt: published}
		if !until.IsZero() {
			d.owner, d.until = "r2", until
		}
		e.db.deliveries = append(e.db.deliveries, d)
		return d
	}
	first := add(destMM, business0.Add(-time.Minute), real0.Add(40*time.Second))
	add(destMM, business0.Add(-30*time.Second), real0.Add(20*time.Second))
	behind := add(destMM, business0.Add(10*time.Second), time.Time{})
	add(destMM, business0.Add(20*time.Second), real0.Add(5*time.Second))
	if n := e.round(t); n != 10*time.Second || e.db.calls["NextLeasedWork"] != 1 {
		t.Errorf("free work behind leased ones: waits %v after %d reads behind, want 10s after 1", n,
			e.db.calls["NextLeasedWork"])
	}
	behind.state = "delivered"
	if n := e.round(t); n != 5*time.Second {
		t.Errorf("only leased work: waits %v, want 5s, the earliest lease", n)
	}
	// The lease of the first row ends after the reconcile, before the worker reads when to wake.
	behind.state = "pending"
	e.db.before["NextDeliveryWork"] = func() { first.owner, first.until = "", time.Time{} }
	if n := e.round(t); n > 0 || e.db.calls["NextLeasedWork"] != 2 {
		t.Errorf("a free first row due now: waits %v after %d reads behind, want none after 2", n,
			e.db.calls["NextLeasedWork"])
	}
	first.owner, first.until = "r2", real0.Add(40*time.Second)

	// A Thread reply behind a leased one of another delivery comes due in 7 s.
	behind.state = "delivered"
	for _, d := range e.db.deliveries {
		d.owner, d.until = "r2", real0.Add(40*time.Second)
	}
	e.db.replies = append(e.db.replies,
		&fakeReply{id: e.db.id(), delivery: first.id, group: groupID, dest: destMM, state: "pending",
			next: business0.Add(-time.Minute), owner: "r2", until: real0.Add(30 * time.Second)},
		&fakeReply{id: e.db.id(), delivery: behind.id, group: groupID, dest: destMM, state: "pending",
			next: business0.Add(7 * time.Second)})
	if n := e.round(t); n != 7*time.Second {
		t.Errorf("a free Thread reply behind a leased one: waits %v, want 7s", n)
	}
	e.db.fail["NextLeasedWork"] = errBoom
	if _, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("a failed read behind the leased rows = %v", err)
	}
}

// TestRoundClaimsPastBrokenFronts: a round reads the Broken fronts once, after its probes, and claims a rank whose first
// 32 due deliveries all belong to Broken Destinations with ClaimDueDeliveriesPastBroken and every other rank with
// ClaimDueDeliveries, here 32 Publications of Destination 11, Broken, at the front of rank 3 and 31 of rank 1. A failed
// read of the fronts claims every rank with ClaimDueDeliveries and fails the round, as a failed read of the memo does;
// the healthy work goes either way. A Destination that recovers in the round's probe makes no Broken front.
func TestRoundClaimsPastBrokenFronts(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit = 600
	r := e.db.routes[routeID]
	r.threshold = 1_000_000
	e.db.routes[routeID] = r
	for i := range 32 {
		e.enqueue(t, newGroup(e, i, "front"), groups.System, created())
	}
	for i := range 31 {
		e.enqueue(t, newGroupOf(e, 100+i, "urgent front", true), groups.System, created())
	}
	e.breakDest(destMM, "down")
	e.business.Advance(time.Second)
	e.db.routeDests[routeID] = []int64{destWH}
	// claimed checks the claims of a round: past are those of ClaimDueDeliveriesPastBroken, by rank.
	claimed := func(name string, past ...string) {
		t.Helper()
		var got []string
		for _, c := range e.db.claims {
			if rest, ok := strings.CutPrefix(c, "ClaimDueDeliveriesPastBroken "); ok && !slices.Contains(got, rest) {
				got = append(got, rest)
			}
		}
		if !slices.Equal(got, past) {
			t.Errorf("%s: the ranks claimed past a Broken front %q, want %q (claims %q)", name, got, past, e.db.claims)
		}
		e.db.claims = nil
	}

	e.db.before["BrokenFronts"] = func() {
		e.db.mu.Lock()
		defer e.db.mu.Unlock()
		if e.db.calls["ClaimBrokenProbes"] != 1 {
			t.Errorf("the fronts read after %d claims of the probes, want 1", e.db.calls["ClaimBrokenProbes"])
		}
	}
	e.enqueue(t, newGroup(e, 200, "healthy"), groups.System, created())
	e.round(t)
	claimed("a Broken front of rank 3", "false false")
	if e.db.calls["BrokenFronts"] != 1 || e.rec.Count(deliverytest.MethodPublish) != 1 {
		t.Errorf("%d reads of the fronts and %d Publications, want 1 and 1, the healthy one",
			e.db.calls["BrokenFronts"], e.rec.Count(deliverytest.MethodPublish))
	}

	e.db.fail["BrokenFronts"] = errBoom
	e.enqueue(t, newGroup(e, 201, "healthy"), groups.System, created())
	if _, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("a round whose read of the fronts fails = %v, want %v", err, errBoom)
	}
	claimed("a failed read of the fronts")
	if e.rec.Count(deliverytest.MethodPublish) != 2 {
		t.Errorf("Publications after a failed read of the fronts %d, want 2", e.rec.Count(deliverytest.MethodPublish))
	}
	delete(e.db.fail, "BrokenFronts")

	// The probe publishes the oldest waiting delivery of Destination 11, which recovers before the fronts are read.
	e.business.Advance(delivery.BrokenProbeInterval)
	e.round(t)
	claimed("a Destination recovered in the round's probe")
	if e.db.dests[destMM].health != "healthy" || e.rec.Count(deliverytest.MethodPublish) != 2+32+31 {
		t.Errorf("Destination 11 %s after %d Publications, want healthy after %d", e.db.dests[destMM].health,
			e.rec.Count(deliverytest.MethodPublish), 2+32+31)
	}
}

// TestDrainBatches: the worker claims delivery.Batch rows at a time until a claim comes back short, and goes back to
// the Urgent ranks after every batch that claimed a row.
func TestDrainBatches(t *testing.T) {
	e := newEnv(t)
	e.w.Batch = 2
	e.db.dests[destMM].limit = 100
	for i := range int64(5) {
		gid := groupID + i
		e.db.groups[gid] = &fakeGroup{id: gid, publicID: "AGAAAAAAAAAB" + string(rune('A'+i)) + "A", number: i,
			title: "g", status: "firing", route: routeID}
		e.enqueue(t, &groups.Group{ID: gid, Number: i, RouteID: routeID, Title: "g", Status: groups.StatusFiring},
			groups.System, created())
	}
	e.round(t)
	// The visit of the Urgent ranks, three empty claims (the drain of rank 1, its batch due now and rank 2), then the
	// claims of the five, the last one short, each followed by a visit of the Urgent ranks again, then the empty claim
	// of the configuration edits that are not Urgent.
	if e.rec.Count(deliverytest.MethodPublish) != 5 || e.db.calls["ClaimDueDeliveries"] != 16 {
		t.Errorf("%d publications in %d claims", e.rec.Count(deliverytest.MethodPublish),
			e.db.calls["ClaimDueDeliveries"])
	}
}

// TestStatesAndLeaderTasks are listAlertGroupDeliveries (C-11.FR-16), muster_delivery_queue and the retention of
// Thread replies.
func TestStatesAndLeaderTasks(t *testing.T) {
	e := newEnv(t)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.breakDest(destWH, "HTTP 503")
	e.round(t)
	states, err := e.svc.States(t.Context(), "agaaaaaaaaaa21")
	if err != nil || len(states) != 2 || states[0].Destination.Name != "hook" ||
		states[0].State != delivery.StateWaitingForBroken || *states[0].Destination.BrokenReason != "HTTP 503" ||
		states[1].State != "delivered" || states[1].MessageURL == nil || states[1].Error != nil {
		t.Fatalf("states %+v, %v", states, err)
	}
	wh := e.db.deliveries[1]
	wh.state, wh.lastError, wh.threadState = "not_delivered", at2("boom"), "unattached"
	states, _ = e.svc.States(t.Context(), "AGAAAAAAAAAA21")
	if *states[0].Error != "boom" || !states[0].ThreadNotAttached {
		t.Errorf("not delivered %+v", states[0])
	}
	for _, id := range []string{"AG000000000000", "RTAAAAAAAAAAAA"} {
		if _, err := e.svc.States(t.Context(), id); !errors.Is(err, delivery.ErrNotFound) {
			t.Errorf("%s = %v", id, err)
		}
	}
	e.db.fail["ListGroupDeliveries"] = errBoom
	if _, err := e.svc.States(t.Context(), "AGAAAAAAAAAA21"); !errors.Is(err, errBoom) {
		t.Errorf("list failed = %v", err)
	}
	e.db.fail["GetGroupForDeliveries"] = errBoom
	if _, err := e.svc.States(t.Context(), "AGAAAAAAAAAA21"); !errors.Is(err, errBoom) {
		t.Errorf("group failed = %v", err)
	}

	if err := e.svc.ExportQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := scrape(t); !strings.Contains(out, `muster_delivery_queue{destination="DSAAAAAAAAAA12"} 0`) ||
		!strings.Contains(out, `muster_delivery_queue{destination="DSAAAAAAAAAA11"} 0`) {
		t.Errorf("queue %s", out)
	}
	e.db.dests[destWH].deleted = true
	if err := e.svc.ExportQueue(t.Context()); err != nil || strings.Contains(scrape(t), `DSAAAAAAAAAA12"} `) {
		t.Errorf("a deleted destination keeps its series: %v", err)
	}
	e.db.fail["CountDeliveryQueues"] = errBoom
	if err := e.svc.ExportQueue(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("count failed = %v", err)
	}

	old := business0.Add(-91 * 24 * time.Hour)
	for i := range 3 {
		e.db.replies = append(e.db.replies, &fakeReply{id: int64(500 + i), state: "sent", created: old},
			&fakeReply{id: int64(600 + i), state: "pending", created: old})
	}
	e.db.replies = append(e.db.replies, &fakeReply{id: 700, state: "sent", created: business0})
	n, err := e.svc.PruneReplies(t.Context(), business0)
	if err != nil || n != 3 || len(e.db.replies) != 4 {
		t.Errorf("pruned %d, %v, left %d", n, err, len(e.db.replies))
	}
	e.db.fail["DeleteExpiredReplies"] = errBoom
	if _, err := e.svc.PruneReplies(t.Context(), business0); !errors.Is(err, errBoom) {
		t.Errorf("delete failed = %v", err)
	}
	e.db.fail["GetRetentionDetailsDays"] = errBoom
	if _, err := e.svc.PruneReplies(t.Context(), business0); !errors.Is(err, errBoom) {
		t.Errorf("days failed = %v", err)
	}
}

// TestPruneDeliveries is the retention of deliveries (C-09.FR-16, #660): those of Alert Groups resolved
// retention.alert_details ago and last changed before then go, in batches until one comes back short, with their
// Thread replies, and so do those whose lease ran out on the real clock; pending ones, those under a running lease,
// waiting and later changed ones, and those of Alert Groups resolved later or still open, stay.
func TestPruneDeliveries(t *testing.T) {
	e := newEnv(t)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business, Real: e.real,
		Renderer: stubRenderer{}})
	old, recent := business0.Add(-91*24*time.Hour), business0.Add(-89*24*time.Hour)
	e.db.groups[901] = &fakeGroup{id: 901, status: "resolved", resolvedAt: &old}
	e.db.groups[902] = &fakeGroup{id: 902, status: "resolved", resolvedAt: &recent}
	e.db.groups[groupID].created = old
	for i := range delivery.RetentionBatch + 3 {
		e.db.deliveries = append(e.db.deliveries, &fakeDelivery{id: int64(10_000 + i), group: 901, state: "delivered"})
	}
	e.db.deliveries = append(e.db.deliveries,
		&fakeDelivery{id: 1, group: 901, state: "pending"},
		&fakeDelivery{id: 2, group: 901, state: "delivered", owner: "r1", until: real0.Add(time.Minute)},
		&fakeDelivery{id: 7, group: 901, state: "withheld", owner: "r9", until: real0.Add(-time.Minute)},
		&fakeDelivery{id: 3, group: 901, state: "delivered"},
		&fakeDelivery{id: 4, group: 902, state: "delivered"},
		&fakeDelivery{id: 5, group: groupID, state: "delivered"},
		&fakeDelivery{id: 6, group: 901, state: "retired", updated: recent})
	e.db.replies = append(e.db.replies, &fakeReply{id: 1, delivery: 3, state: "pending"},
		&fakeReply{id: 2, delivery: 10_000, state: "sent"})
	n, err := e.svc.PruneDeliveries(t.Context(), business0)
	if err != nil || n != delivery.RetentionBatch+4 || e.db.calls["DeleteExpiredDeliveries"] != 2 {
		t.Fatalf("pruned %d in %d deletes, %v", n, e.db.calls["DeleteExpiredDeliveries"], err)
	}
	var left []int64
	for _, d := range e.db.deliveries {
		left = append(left, d.id)
	}
	if !slices.Equal(left, []int64{1, 2, 3, 4, 5, 6}) || len(e.db.replies) != 1 || e.db.replies[0].id != 1 {
		t.Errorf("left deliveries %v, replies %d", left, len(e.db.replies))
	}
	if n, err := e.svc.PruneDeliveries(t.Context(), business0); err != nil || n != 0 {
		t.Errorf("second run pruned %d, %v", n, err)
	}
	e.db.fail["DeleteExpiredDeliveries"] = errBoom
	if _, err := e.svc.PruneDeliveries(t.Context(), business0); !errors.Is(err, errBoom) {
		t.Errorf("delete failed = %v", err)
	}
	e.db.fail["GetRetentionDetailsDays"] = errBoom
	if _, err := e.svc.PruneDeliveries(t.Context(), business0); !errors.Is(err, errBoom) {
		t.Errorf("days failed = %v", err)
	}
}

func at2(s string) *string { return &s }

// TestRecordEvent is C-11.FR-21: a delivery event with its Destination, Alert Group, loudness (Quiet unless said),
// Mentions, error and details; a first Publication that does not come from `created` is Quiet until S-035 decides.
func TestRecordEvent(t *testing.T) {
	e := newEnv(t)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "a"), groups.System)
	e.round(t)
	if c := e.rec.Calls(); len(c) != 1 || c[0].Loudness != groups.Quiet || len(c[0].Mentions) != 0 ||
		e.db.events[0].Loudness != "quiet" {
		t.Errorf("a publication without created %+v", c)
	}
	gid := int64(groupID)
	err := delivery.RecordEvent(t.Context(), e.db, orgID, delivery.Event{At: business0, DestinationID: destMM,
		AlertGroupID: &gid, Kind: delivery.EventNotDelivered, ErrorClass: "unknown", Error: "HTTP 418",
		Detail: map[string]any{"status": 418}})
	last := e.db.events[len(e.db.events)-1]
	if err != nil || last.Kind != "not_delivered" || last.Loudness != "quiet" || last.Error.String != "HTTP 418" ||
		string(last.Detail) != `{"status":418}` || last.ErrorClass.String != "unknown" {
		t.Errorf("event %+v, %v", last, err)
	}
	if err := delivery.RecordEvent(t.Context(), e.db, orgID, delivery.Event{Kind: delivery.EventFinalEdit,
		Detail: map[string]any{"bad": func() {}}}); err == nil {
		t.Error("an unencodable detail")
	}
	e.db.fail["InsertDeliveryEvent"] = errBoom
	if err := delivery.RecordEvent(t.Context(), e.db, orgID, delivery.Event{Kind: delivery.EventFinalEdit}); !errors.Is(
		err, errBoom) {
		t.Errorf("a failed insert = %v", err)
	}
	if delivery.NewStore(e.begin, nil) == nil {
		t.Error("no store")
	}
}

// TestEditWaitsForPress covers C-14.FR-5 and AC-18 with D295: an edit of a Telegram Root message that comes due while
// a press of its Connection is being handled is not made and does not wait; it is rescheduled
// telegram.press_edit_delay later, without an attempt, an error, a delivery_attempt line or a limiter token, as often
// as the press still runs, and goes out once the press has been answered and released the lock. A Publication, which
// a press cannot have caused, never tries the lock.
func TestEditWaitsForPress(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].typ = delivery.TypeTelegram
	e.w.Adapters[delivery.TypeTelegram] = e.rec
	e.db.busyConns = map[int64]bool{connID: true}
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.round(t)
	d := e.only(t)
	if e.rec.Count(deliverytest.MethodPublish) != 1 || d.state != "delivered" || len(e.db.updateLocks) != 0 {
		t.Fatalf("publication %+v, locks tried %v", d, e.db.updateLocks)
	}
	tokens := func() [2]float64 {
		return [2]float64{e.db.buckets[bucketKey{"destination", destMM}].tokens,
			e.db.buckets[bucketKey{"connection", connID}].tokens}
	}
	before := tokens()
	e.log.Reset()
	e.enqueue(t, e.group(groups.StatusAcknowledged, "a"), groups.System,
		groups.Recorded{Seq: 2, Event: groups.EventAcknowledged, Loudness: groups.Quiet})
	for i := range 2 {
		now := e.business.Now()
		e.round(t)
		if e.rec.Count(deliverytest.MethodUpdate) != 0 || d.state != "pending" || d.attempts != 0 ||
			d.errorClass != nil || d.lastError != nil || d.owner != "" ||
			!d.next.Equal(now.Add(delivery.TelegramPressEditDelay)) {
			t.Fatalf("round %d during the press: %+v", i, d)
		}
		if tokens() != before || strings.Contains(e.log.String(), `"event":"delivery_attempt"`) {
			t.Fatalf("round %d spent tokens %v → %v or logged an attempt: %s", i, before, tokens(), e.log)
		}
		// Not due again before the delay.
		e.round(t)
		if len(e.db.updateLocks) != i+1 || e.db.updateLocks[i] != connID {
			t.Fatalf("locks tried %v", e.db.updateLocks)
		}
		e.business.Advance(delivery.TelegramPressEditDelay)
	}
	delete(e.db.busyConns, connID)
	e.round(t)
	if calls := e.rec.Calls(); e.rec.Count(deliverytest.MethodUpdate) != 1 ||
		calls[len(calls)-1].MessageID != *d.messageID || d.state != "delivered" || d.attempts != 0 {
		t.Fatalf("after the press: %+v", d)
	}
	e.db.busyConns[connID] = true
	e.enqueue(t, e.group(groups.StatusResolved, "a"), groups.System,
		groups.Recorded{Seq: 3, Event: groups.EventResolved, Loudness: groups.Quiet})
	e.db.fail["TryShareUpdateLock"] = errBoom
	e.round(t)
	if e.rec.Count(deliverytest.MethodUpdate) != 1 || !strings.Contains(e.log.String(),
		`"event":"delivery_work_failed"`) || !strings.Contains(e.log.String(), "try the update lock") {
		t.Fatalf("a failed try: %s", e.log)
	}
}

// TestIdempotentPublicationKey is C-22.FR-6: a Publication to an Idempotent adapter carries the key
// pub-<Destination public_id>-<delivery id>-<publications + 1>, the same for every retry of it, and the next
// Publication of the delivery — after its Root message was deleted — the next number; an edit carries none. Before a
// retry of a started Publication the worker records no possible duplicate, and keeps the start of the first attempt
// (StartPublication keep), as the outcome decides. A non-Idempotent adapter gets no key.
func TestIdempotentPublicationKey(t *testing.T) {
	e, d, idem := pendingBridge(t)
	e.rec.Script(deliverytest.MethodPublish, timedOut(),
		deliverytest.RetryAfter(time.Second, delivery.ScopeConnection), deliverytest.OK())
	var starts []time.Time
	for range 3 {
		e.round(t)
		if d.started != nil {
			starts = append(starts, *d.started)
		}
		e.business.Set(d.next.Add(time.Second))
	}
	first := fmt.Sprintf("pub-%s-%d-1", bridgePublicID, d.id)
	if !slices.Equal(idem.Keys(), []string{first, first, first}) || d.state != "delivered" {
		t.Fatalf("keys %v, delivery %+v", idem.Keys(), d)
	}
	if e.db.calls["MarkPossibleDuplicate"] != 0 || !slices.Equal(starts, []time.Time{business0, business0, business0}) {
		t.Errorf("before the retries: %d possible duplicates, starts %v", e.db.calls["MarkPossibleDuplicate"], starts)
	}
	e.enqueue(t, e.group(groups.StatusAcknowledged, "a"), person, groups.Recorded{Seq: 2,
		Event: groups.EventAcknowledged, Loudness: groups.Quiet})
	e.rec.Script(deliverytest.MethodUpdate, deliverytest.Failure(delivery.OutcomeGone, "The message no longer exists."))
	e.round(t)
	e.round(t)
	second := fmt.Sprintf("pub-%s-%d-2", bridgePublicID, d.id)
	if !slices.Equal(idem.Keys(), []string{first, first, first, "", second}) || d.publications != 2 {
		t.Errorf("after the deletion: keys %v, publications %d", idem.Keys(), d.publications)
	}
	mm, _ := pending(t)
	keys := &keyRecorder{Recorder: mm.rec}
	mm.w.Adapters[delivery.TypeMattermost] = keys
	mm.round(t)
	if !slices.Equal(keys.Keys(), []string{""}) || mm.rec.Count(deliverytest.MethodPublish) != 1 {
		t.Errorf("mattermost keys %v", keys.Keys())
	}
}

// TestLoudEventMentions is C-28.FR-4, C-26.FR-5, C-11.FR-20 and C-17.FR-2 in the lifecycle event tables, whose
// Mentions delivery takes from the recorded event, and in the table of delivery events: destination_joined
// mentions the entries for new_alert_group and an ack timeout notice those for ack_timeout; Reminders and
// auto-unacknowledge mention the Owner and a Takeover the previous Owner whatever the entries, a Reopen into
// acknowledged only the Owner; an edit and a Quiet message mention nobody; the first publication of a Storm summary
// mentions the entries for storm_started (C-28.FR-7). The worker leaves the time of a Loud Publication to the
// Mentioner, which takes the On-call at the time of the event, read in the transaction of the attempt
// (mentions.TestResolveEventTime), so that an attempt delayed past a change of Shift still mentions the On-call of the
// event.
func TestLoudEventMentions(t *testing.T) {
	row := func(e groups.Event, v groups.Variant) groups.Row {
		t.Helper()
		for _, r := range groups.Table {
			if r.Event == e && r.Variant == v {
				return r
			}
		}
		t.Fatalf("no row %s/%s", e, v)
		return groups.Row{}
	}
	for _, tc := range []struct {
		event   groups.Event
		variant groups.Variant
		want    []groups.Mention
	}{
		{groups.EventDestinationJoined, groups.VariantFiring, []groups.Mention{groups.MentionNewAlertGroup}},
		{groups.EventAckTimeout, groups.VariantAny, []groups.Mention{groups.MentionAckTimeout}},
		{groups.EventReminder, groups.VariantAny, []groups.Mention{groups.MentionOwner}},
		{groups.EventAutoUnacknowledged, groups.VariantAny, []groups.Mention{groups.MentionOwner}},
		{groups.EventTakeover, groups.VariantAny, []groups.Mention{groups.MentionPreviousOwner}},
		{groups.EventReopened, groups.VariantAcknowledged, []groups.Mention{groups.MentionOwner}},
		{groups.EventUrgencyRaised, groups.VariantRemoves, []groups.Mention{groups.MentionOwner,
			groups.MentionRiseToUrgent}},
		{groups.EventDestinationJoined, groups.VariantAcknowledged, nil},
	} {
		if r := row(tc.event, tc.variant); !slices.Equal(r.Mentions, tc.want) {
			t.Errorf("%s/%s mentions %v, want %v", tc.event, tc.variant, r.Mentions, tc.want)
		}
	}
	for _, r := range groups.Table {
		if r.Loudness == groups.Quiet && len(r.Mentions) > 0 {
			t.Errorf("a Quiet row %s/%s mentions %v", r.Event, r.Variant, r.Mentions)
		}
	}
	for _, r := range delivery.DeliveryEvents {
		want := []groups.Mention(nil)
		switch r.Name {
		case delivery.DeliveryStormSummary:
			want = []groups.Mention{delivery.MentionStormStarted}
		case delivery.DeliveryAfterRecovery:
			want = []groups.Mention{groups.MentionNewAlertGroup}
		}
		if !slices.Equal(r.Mentions, want) {
			t.Errorf("%s mentions %v, want %v", r.Name, r.Mentions, want)
		}
	}

	e := newEnv(t)
	m := &fakeMentioner{}
	e.w.Mentions = m
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.business.Advance(time.Minute)
	e.round(t)
	if len(m.reqs) != 1 || !m.reqs[0].At.IsZero() || m.reqs[0].StormID != 0 || m.reqs[0].AlertGroupID != groupID {
		t.Errorf("requests %+v", m.reqs)
	}
}

// TestWorkerHoldsKeptBackPublication is C-34.FR-11 in the worker: a first Publication it claims while Maintenance
// windows keep its Alert Group back — one that no change of its Desired state held, such as one published afresh in a
// Destination its Route joined — is held without a call (HoldLeased) and stays held, no work of the queue, while an
// edit of a Root message the Alert Group has goes out; a failing hold leaves the delivery to the next round.
func TestWorkerHoldsKeptBackPublication(t *testing.T) {
	e := newEnv(t)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.db.dests[destWH].limit = 600
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	wh := e.deliveryOf(groupID, destWH)
	wh.state = "withheld" // its Publication is not due yet: only the Mattermost Root message is published
	e.round(t)
	e.rec.Reset()
	wh.state = "pending"
	e.db.groups[groupID].keptBack = true
	e.enqueue(t, e.group(groups.StatusFiring, "b"), groups.System)

	e.db.fail["HoldLeased"] = errBoom
	e.round(t)
	if wh.heldMaintenance || !strings.Contains(e.log.String(), "hold the delivery of the kept-back alert group: boom") {
		t.Fatalf("a failing hold: %+v, log %s", wh, e.log)
	}
	calls := e.rec.Calls()
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Destination.ID != destMM {
		t.Errorf("calls while kept back %+v", calls)
	}
	delete(e.db.fail, "HoldLeased")
	e.real.Advance(delivery.Lease)
	e.rec.Reset()
	e.round(t)
	if !wh.heldMaintenance || wh.owner != "" || wh.publishedAt != nil || wh.state != "pending" ||
		len(e.rec.Calls()) != 0 {
		t.Errorf("the Publication while kept back %+v, calls %+v", wh, e.rec.Calls())
	}
	e.real.Advance(delivery.Lease)
	e.business.Advance(time.Hour)
	e.rec.Reset()
	e.round(t)
	if len(e.rec.Calls()) != 0 {
		t.Errorf("a held Publication was claimed %+v", e.rec.Calls())
	}
	if !wh.next.Equal(infinity) {
		t.Errorf("the held Publication is due at %v, not at infinity", wh.next)
	}
}

// keepBackNow renders the Alert Group of the fixtures as the dispatcher does when a Maintenance window starts to keep
// it back until windowEnd, from a hook of the fake or the recorder, so it returns its error instead of failing.
func (e *env) keepBackNow(ctx context.Context, g *groups.Group) error {
	e.db.mu.Lock()
	fg := e.db.groups[g.ID]
	fg.keptBack, fg.maintenanceUntil = true, windowEnd
	e.db.mu.Unlock()
	g.KeptBack = true
	return e.svc.Enqueue(ctx, nil, groups.Rendering{Group: g, Actor: groups.System,
		Events: []groups.Recorded{maintenanceStarted(2)}, KeptBack: true})
}

// TestWorkerKeptBackDuringFirstPublication is C-34.FR-11 for a window that starts to keep an Alert Group back while
// its first Publication is in flight: the rendering of maintenance_started holds the delivery, which has no Root
// message yet, and the Publication's outcome ends the hold (RecordDelivered), so the Root message it made is edited,
// Quietly, with the mark, and nothing is left held.
func TestWorkerKeptBackDuringFirstPublication(t *testing.T) {
	e := newEnv(t)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	g := e.group(groups.StatusFiring, "a")
	var keepErr error
	var heldInFlight bool
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK},
		Then: func() {
			keepErr = e.keepBackNow(t.Context(), g)
			e.db.mu.Lock()
			heldInFlight = e.db.deliveries[0].heldMaintenance
			e.db.mu.Unlock()
		}})
	e.round(t)
	e.round(t)
	d := e.only(t)
	if keepErr != nil || !heldInFlight {
		t.Fatalf("the window's rendering in flight: %v, held %v", keepErr, heldInFlight)
	}
	calls := e.rec.Calls()
	if len(calls) != 2 || calls[0].Method != deliverytest.MethodPublish || strings.Contains(textOf(calls[0]), markText) ||
		calls[1].Method != deliverytest.MethodUpdate || calls[1].Loudness != groups.Quiet ||
		!strings.Contains(textOf(calls[1]), markText) {
		t.Errorf("calls %+v, want the Publication and then a Quiet edit with the mark", calls)
	}
	if d.heldMaintenance || d.publishedAt == nil || d.state != "delivered" {
		t.Errorf("the delivery %+v", d)
	}
}

// TestWorkerHoldReadsKeptBackAgain is C-34.FR-11 for a release that commits between the worker's read of the Alert
// Group and its hold: HoldLeased reads kept_back again (under the Alert Group's lock in PostgreSQL), so the delivery is
// not held but freed, and published by a later claim instead of staying held forever. A delivery that a window's
// rendering held after the worker leased it — read as held, its Alert Group read as from before that rendering — is
// held without a call, not published.
func TestWorkerHoldReadsKeptBackAgain(t *testing.T) {
	e := newEnv(t)
	e.db.groups[groupID].keptBack = true
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	d := e.only(t)
	e.db.before["HoldLeased"] = func() {
		e.db.mu.Lock()
		e.db.groups[groupID].keptBack = false
		e.db.mu.Unlock()
	}
	e.round(t)
	if d.heldMaintenance {
		t.Fatalf("held after the release: %+v", d)
	}
	e.round(t)
	if e.rec.Count(deliverytest.MethodPublish) != 1 || d.publishedAt == nil || d.heldMaintenance {
		t.Errorf("the released Publication: calls %+v, delivery %+v", e.rec.Calls(), d)
	}

	e = newEnv(t)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	d = e.only(t)
	var keepErr error
	e.db.before["GetLeasedDelivery"] = func() {
		keepErr = e.keepBackNow(t.Context(), e.group(groups.StatusFiring, "a"))
		e.db.mu.Lock()
		e.db.groups[groupID].keptBack = false // read as before the window's rendering committed
		e.db.mu.Unlock()
		e.db.before["HoldLeased"] = func() {
			e.db.mu.Lock()
			e.db.groups[groupID].keptBack = true // read again under the lock: committed
			e.db.mu.Unlock()
		}
	}
	e.round(t)
	if keepErr != nil || len(e.rec.Calls()) != 0 || !d.heldMaintenance || d.owner != "" || !d.next.Equal(infinity) ||
		d.publishedAt != nil {
		t.Errorf("a held delivery read with a stale Alert Group: %v, calls %+v, delivery %+v", keepErr, e.rec.Calls(), d)
	}
}

// sharedTarget is one channel and its discussion group behind two Destinations.
type sharedTarget struct{ telegram.Target }

func (s sharedTarget) TelegramTarget(context.Context, int64) (telegram.Target, error) {
	return s.Target, nil
}

func (s sharedTarget) TelegramConn(_ context.Context, id string) (telegram.Conn, error) {
	return telegram.Conn{ID: s.ConnectionID, PublicID: id, Client: s.Client}, nil
}

func telegram429(t *testing.T, connection int64, holds telegram.ChatHolds) (*telegram.Adapter, *faketelegram.Fake) {
	t.Helper()
	return telegram429Recorded(t, connection, holds, clock.Clocks{Real: clock.Real{}}, nil, 7)
}

type delayedRecord func()

func (f delayedRecord) Record(context.Context, outbound.Record) { f() }

func telegram429Recorded(t *testing.T, connection int64, holds telegram.ChatHolds,
	clocks clock.Clocks, record outbound.Recorder, delay int) (*telegram.Adapter, *faketelegram.Fake) {
	t.Helper()
	f := faketelegram.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(t.Context()) })
	if err := f.SetFault(fakeserver.Fault{Path: "/bot*/sendMessage", Status: 429, RetryAfterSeconds: delay}); err != nil {
		t.Fatal(err)
	}
	p, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := telegram.NewClient(telegram.Network{Policy: outbound.StaticPolicy(p), Log: logging.New(&bytes.Buffer{}, logging.LevelInfo),
		Real: clocks.Real, Recorder: record}, telegram.Settings{BaseURL: f.URL(), Token: faketelegram.SecondBotToken,
		Business: clocks.Business, Owner: outbound.Owner{Connection: connection}})
	if err != nil {
		t.Fatal(err)
	}
	target := sharedTarget{telegram.Target{
		Client: c, ConnectionID: connection, ChannelID: faketelegram.ChannelID, GroupID: faketelegram.GroupID}}
	return &telegram.Adapter{Holds: holds, Targets: target, Conns: target}, f
}

func TestTelegramSharedHoldAttempts(t *testing.T) {
	for _, kind := range []string{"publication", "update", "thread_reply"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			e.db.directQueue = &directQueue{}
			d1, d2 := e.db.dests[destMM], e.db.dests[destWH]
			d1.typ, d2.typ, d2.connection = delivery.TypeTelegram, delivery.TypeTelegram, d1.connection
			e.db.routeDests[routeID] = []int64{d1.id, d2.id}
			e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
			if kind != "publication" {
				e.w.Adapters[delivery.TypeTelegram] = e.rec
				e.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""), publishedAs("42", ""))
				e.round(t)
				e.business.Advance(time.Minute)
				e.log.Reset()
			}
			a, f := telegram429(t, connID, e.svc)
			e.w.Adapters[delivery.TypeTelegram] = a
			switch kind {
			case "update":
				if err := f.SetFault(fakeserver.Fault{Path: "/bot*/editMessageText", Status: 429, RetryAfterSeconds: 7}); err != nil {
					t.Fatal(err)
				}
				e.enqueue(t, e.group(groups.StatusFiring, "b"), groups.System, annotatedEvent())
			case "thread_reply":
				e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, alertsAdded(2, groups.StatusFiring, "fp2"))
			}
			count := func() uint64 {
				return metrics.DeliveryAttempts.With(d1.publicID, kind, "retry_after").Get() +
					metrics.DeliveryAttempts.With(d2.publicID, kind, "retry_after").Get()
			}
			before := count()
			e.round(t)
			lines := attemptLines(t, e.log.String())
			if n := count() - before; n != 1 || len(f.Requests()) != 1 || len(lines) != 1 || lines[0].Kind != kind ||
				lines[0].Code != 429 || lines[0].Outcome != "retry_after" {
				t.Fatalf("%d HTTP requests, %d attempts counted, lines %+v", len(f.Requests()), n, lines)
			}
			due := e.business.Now().Add(7*time.Second + delivery.TokenMargin)
			pending := 0
			for _, d := range e.db.deliveries {
				if kind != "thread_reply" && d.state == "pending" && d.owner == "" && d.attempts == 0 && d.next.Equal(due) {
					pending++
				}
			}
			for _, r := range e.db.replies {
				if kind == "thread_reply" && r.state == "pending" && r.owner == "" && r.attempts == 0 && r.next.Equal(due) {
					pending++
				}
			}
			if pending != 2 {
				t.Fatalf("%d of 2 Destinations waiting for the hold", pending)
			}
		})
	}
}

func TestHeldPointerAndFallback(t *testing.T) {
	held := deliverytest.RetryAfter(7*time.Second, delivery.ScopeDestination)
	held.Outcome.NotSent = true
	t.Run("pointer after a republication", func(t *testing.T) {
		e, d, _ := publishedWindowed(t)
		e.log.Reset()
		e.business.Advance(11 * time.Minute)
		e.rec.Script(deliverytest.MethodPublish, publishedAs("m2", "t-2"))
		e.rec.Script(deliverytest.MethodReply, held)
		e.acknowledged(t, 2)
		e.round(t)
		if lines := attemptLines(t, e.log.String()); d.state != "delivered" || len(lines) != 1 || lines[0].Kind != "publication" ||
			lines[0].Outcome != "delivered" || e.rec.Count(deliverytest.MethodReply) != 1 {
			t.Fatalf("held pointer: %+v", lines)
		}
	})
	t.Run("plain text after rejected markup", func(t *testing.T) {
		e, d := pending(t)
		e.rec.Script(deliverytest.MethodPublish, deliverytest.Failure(delivery.OutcomeMarkupRejected, "markup"), held)
		e.round(t)
		if lines := attemptLines(t, e.log.String()); d.state != "pending" || len(lines) != 1 || lines[0].Outcome != "markup_rejected" ||
			e.rec.Count(deliverytest.MethodPublish) != 2 || !d.next.Equal(business0.Add(7*time.Second+delivery.TokenMargin)) {
			t.Fatalf("held plaintext fallback: %+v", lines)
		}
	})
}

func TestTelegramDeadlineAfterWait(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		for _, delay := range []time.Duration{5 * time.Second, 9 * time.Second} {
			t.Run(fmt.Sprintf("interactive %v lock %s", interactive, delay), func(t *testing.T) {
				e := newEnv(t)
				e.db.directQueue = &directQueue{onLock: func() { e.business.Advance(delay) }}
				e.db.dests[destMM].typ = delivery.TypeTelegram
				a, f := telegram429(t, connID, e.svc)
				until := e.business.Now().Add(7 * time.Second)
				if interactive {
					path := &delivery.Interactive{OrgID: orgID, Store: e.store, Clocks: e.w.Lease.Clocks}
					d := delivery.Destination{ID: destMM, Type: delivery.TypeTelegram, Connection: e.db.dests[destMM].connection}
					out, err := path.Do(t.Context(), delivery.Subject{Destination: &d}, delivery.PublishOp(a, delivery.Message{Lines: []string{"test"}}))
					if err != nil || out.Status != 429 {
						t.Fatalf("interactive: %d, %v", out.Status, err)
					}
				} else {
					e.w.Adapters[delivery.TypeTelegram] = a
					e.enqueue(t, e.group(groups.StatusFiring, "test"), groups.System, created())
					e.round(t)
					if got := e.only(t).next; !got.Equal(until.Add(delivery.TokenMargin)) {
						t.Errorf("retry %s, want %s plus the token margin", got, until)
					}
				}
				b := e.db.buckets[bucketKey{"destination", destMM}]
				if len(f.Requests()) != 1 || !e.db.holdUntil.Equal(until) || b == nil || !b.refilled.Equal(until) {
					t.Fatalf("lock %s, bucket %+v, shared deadline %s, want %s", delay, b, e.db.holdUntil, until)
				}
			})
		}
	}
}

// Return an already observed hold to the worker after part of it has elapsed.
type delayedTelegramHold struct {
	*delivery.Service
	advance func()
}

func (h delayedTelegramHold) TelegramHold(ctx context.Context, id int64, chat string) (delivery.Outcome, error) {
	out, err := h.Service.TelegramHold(ctx, id, chat)
	h.advance()
	return out, err
}

// Pause between the Page taking its token and the bot becoming available.
type duringTelegramLookup struct {
	telegram.ConnLookup
	pause func()
}

func (d duringTelegramLookup) TelegramConn(ctx context.Context, id string) (telegram.Conn, error) {
	d.pause()
	return d.ConnLookup.TelegramConn(ctx, id)
}

func TestTelegramPageBeforeSend(t *testing.T) {
	for _, tc := range []struct{ change, state, reason string }{
		{"new owner", "", ""},
		{"expired behind bucket", "", ""},
		{"expired during renewal", "", ""},
		{"cancelled", "", ""},
		{"hold read failed", "", ""},
		{"renewal failed", "", ""},
		{"link replaced", "not_delivered", groups.PageAccountLinkDeleted},
		{"link removed", "not_delivered", groups.PageAccountLinkDeleted},
		{"setting disabled", "not_delivered", groups.PageDirectMessagesDisabled},
		{"disabled during renewal", "not_delivered", groups.PageDirectMessagesDisabled},
		{"user demoted", "not_delivered", groups.PageNoAccountLink},
		{"Connection deleted", "not_delivered", groups.PageConnectionDeleted},
		{"run stopped", "dropped", ""},
		{"chains restarted", "dropped", ""},
	} {
		t.Run(tc.change, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			q.row.ConnectionID = connID
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a, f := telegram429(t, connID, e.svc)
			expire := func() { e.real.Advance(e.w.Lease.Duration) }
			a.Conns = duringTelegramLookup{a.Conns, func() {
				switch tc.change {
				case "new owner":
					q.claimed.Owner = "another"
				case "expired behind bucket":
					q.onLock = expire
				case "expired during renewal":
					q.onStart = func() { e.begin.onCommit = expire }
				case "cancelled":
					q.onHoldRead = cancel
				case "hold read failed":
					q.fail = "held"
				case "renewal failed":
					q.fail = "start"
				case "link replaced":
					q.row.Account = "85296375"
				case "link removed":
					q.row.Account = ""
				case "setting disabled":
					q.row.Enabled = false
				case "disabled during renewal":
					q.onStart = func() { q.row.Enabled = false }
				case "user demoted":
					q.onHoldRead = func() { q.row.Eligible = false }
				case "Connection deleted":
					q.row.Deleted = true
				case "run stopped":
					q.row.Stopped = true
				case "chains restarted":
					q.row.Generation++
				}
				if tc.state != "" {
					// A stop or refusal wins over a concurrent hold.
					q.holdUntil = e.business.Now().Add(time.Minute)
				}
			}}
			e.w.Adapters[delivery.TypeTelegram] = a
			if _, err := e.w.Round(ctx); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if e.db.calls["TakeTokens"] != 1 || len(f.Requests()) != 0 || !q.limitedAt.IsZero() || strings.Contains(e.log.String(), "direct_message_attempt_failed") {
				t.Fatal("sent a request or recorded a Telegram answer")
			}
			if tc.state == "" {
				if len(q.recorded) != 0 || len(q.ended) != 0 {
					t.Fatalf("settled after losing permission to proceed: %+v", q.recorded)
				}
				return
			}
			if len(q.recorded) != 1 || len(q.ended) != 1 || q.ended[0].Delivered || q.ended[0].Reason != tc.reason ||
				q.recorded[0].State != tc.state || q.recorded[0].Counted || q.recorded[0].ErrorClass.Valid {
				t.Fatalf("prepared Page: records %+v, outcomes %+v", q.recorded, q.ended)
			}
		})
	}
}

// The lookup nearly uses up the original lease. A stop while Telegram
// acknowledges the request must leave this one accepted Page delivered.
func TestTelegramPageSendLease(t *testing.T) {
	e := roundEnv(t, 0)
	q := addDirectQueue(e, 1)
	q.row.ConnectionID = connID
	a, f := telegram429Recorded(t, connID, e.svc, e.w.Lease.Clocks, delayedRecord(func() {
		if e.begin.open != 0 {
			t.Error("a transaction crossed the HTTP request")
		}
		e.real.Advance(2 * time.Second)
		q.row.Stopped = true
	}), 7)
	f.ResetFaults()
	if _, _, err := f.SendPrivate(t.Context(), faketelegram.Private{Token: faketelegram.SecondBotToken,
		From: faketelegram.Sender{ID: 85296374}, Text: "/start"}); err != nil {
		t.Fatal(err)
	}
	a.Conns = duringTelegramLookup{a.Conns, func() { e.real.Advance(e.w.Lease.Duration - time.Second) }}
	e.w.Adapters[delivery.TypeTelegram] = a
	e.round(t)
	if !q.row.Stopped || len(f.Requests()) != 1 || e.db.calls["TakeTokens"] != 1 || len(q.recorded) != 1 ||
		q.recorded[0].State != "sent" || !q.recorded[0].Counted || len(q.ended) != 1 || !q.ended[0].Delivered {
		t.Fatalf("accepted Page lost after a slow lookup: %+v", q.recorded)
	}
}

func TestTelegramPreparedPage(t *testing.T) {
	for _, tc := range []struct{ chat, connection int }{{7, 0}, {0, 7}, {9, 7}, {7, 9}} {
		t.Run(fmt.Sprintf("chat %d Connection %d", tc.chat, tc.connection), func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			q.row.ConnectionID = connID
			now := e.business.Now()
			chat := now.Add(time.Duration(tc.chat) * time.Second)
			connection := now.Add(time.Duration(tc.connection) * time.Second)
			a, f := telegram429(t, connID, e.svc)
			q.onHoldRead = func() {
				e.begin.onCommit = func() { e.business.Advance(2 * time.Second) }
			}
			a.Conns = duringTelegramLookup{a.Conns, func() {
				q.holdUntil, q.connectionUntil = chat, connection
			}}
			e.w.Adapters[delivery.TypeTelegram] = a
			e.round(t)
			if !e.business.Now().Equal(now.Add(2*time.Second)) || len(f.Requests()) != 0 || len(q.recorded) != 1 || len(q.ended) != 0 ||
				!q.limitedAt.IsZero() || !q.holdUntil.Equal(chat) || strings.Contains(e.log.String(), "direct_message_attempt_failed") {
				t.Fatalf("prepared Page: %d requests, receipt %v, records %+v", len(f.Requests()), q.limitedAt, q.recorded)
			}
			due := now.Add(time.Duration(max(tc.chat, tc.connection)) * time.Second)
			if r := q.recorded[0]; r.State != "waiting" || !r.Due.Equal(due) || r.Counted || r.ErrorClass.Valid {
				t.Fatalf("Page should wait until %v without an attempt: %+v", due, r)
			}
			f.ResetFaults()
			if _, _, err := f.SendPrivate(t.Context(), faketelegram.Private{Token: faketelegram.SecondBotToken,
				From: faketelegram.Sender{ID: 85296374}, Text: "/start"}); err != nil {
				t.Fatal(err)
			}
			// Return the same Page to the queue at its recorded deadline.
			q.next, q.remaining, q.due = 0, 1, q.recorded[0].Due
			q.onHoldRead = nil
			e.business.Set(due)
			e.round(t)
			if len(f.Requests()) != 1 || len(q.recorded) != 2 || !q.recorded[1].Counted ||
				len(q.ended) != 1 || !q.ended[0].Delivered {
				t.Fatal("expected one delivered Page at expiry")
			}
		})
	}
}

func TestTelegramSharedDeadlineAfterRead(t *testing.T) {
	e := newEnv(t)
	until := e.business.Now().Add(7 * time.Second)
	e.db.directQueue = &directQueue{holdUntil: until}
	e.db.dests[destMM].typ = delivery.TypeTelegram
	a, f := telegram429(t, connID, delayedTelegramHold{e.svc, func() { e.business.Advance(5 * time.Second) }})
	e.w.Adapters[delivery.TypeTelegram] = a
	e.enqueue(t, e.group(groups.StatusFiring, "held"), groups.System, created())
	e.round(t)
	b := e.db.buckets[bucketKey{"destination", destMM}]
	if len(f.Requests()) != 0 || b == nil || !b.refilled.Equal(until) ||
		!e.only(t).next.Equal(until.Add(delivery.TokenMargin)) || len(attemptLines(t, e.log.String())) != 0 {
		t.Fatalf("shared hold changed in the worker: %+v, bucket %+v", e.only(t), b)
	}
}

// A Connection hold observed after preparation can overlap the target chat's
// own wait. Neither deadline should be copied into the other limiter.
func TestTelegramPreparedHold(t *testing.T) {
	for _, tc := range []struct {
		kind             string
		chat, connection int
	}{
		{"publication", 0, 7},
		{"update", 3, 7},
		{"thread_reply", 9, 7},
		{"publication", 7, -1},
	} {
		t.Run(fmt.Sprintf("%s chat %d Connection %d", tc.kind, tc.chat, tc.connection), func(t *testing.T) {
			e := newEnv(t)
			q := &directQueue{}
			e.db.directQueue = q
			d := e.db.dests[destMM]
			d.typ = delivery.TypeTelegram
			e.enqueue(t, e.group(groups.StatusFiring, "first"), groups.System, created())
			if tc.kind != "publication" {
				e.w.Adapters[delivery.TypeTelegram] = e.rec
				e.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
				e.round(t)
				e.business.Advance(time.Minute)
				e.log.Reset()
			}
			switch tc.kind {
			case "update":
				e.enqueue(t, e.group(groups.StatusFiring, "changed"), groups.System, annotatedEvent())
			case "thread_reply":
				e.enqueue(t, e.group(groups.StatusFiring, "first"), groups.System, alertsAdded(2, groups.StatusFiring, "fp2"))
			}
			at := e.business.Now()
			q.holdUntil = at.Add(time.Duration(tc.chat) * time.Second)
			q.connectionUntil = at.Add(time.Duration(tc.connection) * time.Second)
			a, f := telegram429(t, connID, e.svc)
			e.w.Adapters[delivery.TypeTelegram] = a
			counter := metrics.DeliveryAttempts.With(d.publicID, tc.kind, "retry_after")
			before := counter.Get()
			e.round(t)
			if len(f.Requests()) != 0 || counter.Get() != before || len(attemptLines(t, e.log.String())) != 0 {
				t.Fatal("made or counted a request during a shared hold")
			}
			due := at.Add(time.Duration(max(tc.chat, tc.connection))*time.Second + delivery.TokenMargin)
			if tc.kind == "thread_reply" {
				if rows := e.db.replies; len(rows) != 1 || rows[0].state != "pending" || rows[0].attempts != 0 || !rows[0].next.Equal(due) {
					t.Fatalf("expected one reply due at %v", due)
				}
			} else if row := e.only(t); row.state != "pending" || row.attempts != 0 || !row.next.Equal(due) {
				t.Fatalf("delivery due at %v, want %v", row.next, due)
			}
			if b := e.db.buckets[bucketKey{"connection", connID}]; b == nil || !b.refilled.Equal(at.Add(time.Duration(max(tc.connection, 0))*time.Second)) {
				t.Fatalf("the chat changed the Connection deadline: %+v", b)
			}
			e.business.Set(due)
			if hold, err := e.svc.TelegramHold(t.Context(), connID, "ignored"); err != nil || hold.NotSent || hold.Kind != "" {
				t.Fatalf("expired hold: %+v, %v", hold, err)
			}
		})
	}
}

func TestNativePreparedHold(t *testing.T) {
	for _, method := range []string{deliverytest.MethodPublish, deliverytest.MethodUpdate, deliverytest.MethodReply} {
		for _, plain := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/plain=%t", method, plain), func(t *testing.T) {
				e, d := pending(t)
				if method != deliverytest.MethodPublish {
					e.round(t)
					e.rec.Reset()
					if method == deliverytest.MethodReply {
						e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, alertsAdded(2, groups.StatusFiring, "fp00"))
					} else {
						e.acknowledged(t, 2)
					}
				}
				e.log.Reset()
				until := e.business.Now().Add(9 * time.Second)
				hold := func() {
					e.db.mu.Lock()
					defer e.db.mu.Unlock()
					e.db.buckets[bucketKey{"connection", connID}] = &fakeBucket{tokens: 1, refilled: until}
				}
				ctx := t.Context()
				want := 0
				if plain {
					rejected := deliverytest.Failure(delivery.OutcomeMarkupRejected, "markup")
					rejected.Then = hold
					e.rec.Script(method, rejected)
					want = 1
				} else {
					ctx = delivery.WithRoundHook(ctx, func(event string, _ int64) {
						if event == delivery.RoundRuns {
							hold()
						}
					})
				}
				if _, err := e.w.Round(ctx); err != nil {
					t.Fatal(err)
				}
				if n := e.rec.Count(method); n != want {
					t.Fatalf("%d calls, want %d", n, want)
				}
				due := until.Add(delivery.TokenMargin)
				if method == deliverytest.MethodReply {
					r := e.db.replies[0]
					if r.state != "pending" || r.attempts != 0 || r.owner != "" || !r.next.Equal(due) {
						t.Fatalf("reply: %+v", r)
					}
				} else if d.state != "pending" || d.attempts != 0 || d.owner != "" || !d.next.Equal(due) || method == deliverytest.MethodPublish && d.started != nil {
					t.Fatalf("delivery: %+v", d)
				}
				e.business.Set(due)
				e.round(t)
				if n := e.rec.Count(method); n != want+1 {
					t.Fatalf("%d calls after hold", n)
				}
			})
		}
	}
}

func (f *fakeDB) NativeConnectionHold(_ context.Context, p dbgen.NativeConnectionHoldParams) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("NativeConnectionHold"); err != nil {
		return time.Time{}, err
	}
	if b := f.buckets[bucketKey{"connection", p.ConnectionID}]; b != nil && b.tokens == 1 {
		return b.refilled, nil
	}
	return time.Time{}, nil
}
