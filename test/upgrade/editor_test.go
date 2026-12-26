// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

func checkEditorExpansion(t *testing.T, pool *pgxpool.Pool, schema uint) {
	t.Helper()
	var columns, triggers, constraints, tables int
	err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM pg_attribute WHERE NOT attisdropped AND
			(attrelid,attname) IN ((to_regclass('destinations'),'is_test'),
				(to_regclass('message_profile_upgrade'),'editor_ready'),
				(to_regclass('message_profile_upgrade'),'editor_since'),
				(to_regclass('message_profile_drain'),'editor_legacy_at'),
				(to_regclass('message_profile_drain'),'editor_claim_revision'))),
		(SELECT count(*) FROM pg_trigger WHERE tgenabled='O'
			AND tgname IN ('replica_editor_history','editor_retained_claim','replica_profile_drain')),
		(SELECT count(*) FROM pg_constraint WHERE convalidated
			AND conname IN ('editor_ready_check','destinations_test_messenger_check')),
		(SELECT count(*) FROM pg_class WHERE relname IN
			('message_test_sessions','message_test_operations','message_test_posts'))`).
		Scan(&columns, &triggers, &constraints, &tables)
	if err != nil || schema < editorSchema && tables != 0 || schema >= editorSchema && tables != 3 ||
		schema >= markerSchema && (columns != 5 || triggers != 4 || constraints != 2) ||
		schema < markerSchema && (columns != 0 || triggers != 0 || constraints != 0) {
		t.Fatalf("schema %d editor columns=%d triggers=%d validated=%d session tables=%d: %v",
			schema, columns, triggers, constraints, tables, err)
	}
}

// A Destination on a separate Connection remains available while the
// Mattermost retry keeps its limiter on hold. Only the candidate knows
// is_test. Each process writes through its own version of the API.
func (f *fixture) markAcrossVersions(old, next api, id string, original response) string {
	t := f.t
	t.Helper()
	path := "/api/v1/destinations/" + id
	first := next.request(t, http.MethodGet, path, nil, http.StatusOK)
	if first.body["is_test"] != false || first.etag != original.etag || first.body["connection_id"] != original.body["connection_id"] {
		t.Fatal("expansion did not preserve an ordinary Destination")
	}
	const preview = "/api/v1/message-test-targets/preview"
	input := object{"destination_id": id, "editor_id": "upgrade"}
	warning := next.request(t, http.MethodPost, preview, input, http.StatusOK).body
	if warning["confirmation_required"] != true || warning["chat_id"] != fakebridge.ChannelAlerts ||
		warning["destination_etag"] != first.etag || warning["destination_name"] != original.body["name"] {
		t.Fatal("ordinary warning did not match the previous Destination")
	}
	input["confirmation"] = warning["confirmation"]
	next.request(t, http.MethodPost, preview, input, http.StatusOK)
	body := object{"type": "bridge", "connection_id": original.body["connection_id"], "channel_id": original.body["channel_id"],
		"name": original.body["name"], "limiter": original.body["limiter"], "mentions": noMentions(), "is_test": true}
	marked := next.call(t.Context(), http.MethodPut, path, body, first.etag)
	if marked.err != nil || marked.status != http.StatusOK || marked.body["is_test"] != true || marked.etag == first.etag {
		t.Fatalf("candidate mark: status %d, %v", marked.status, marked.err)
	}
	read := old.request(t, http.MethodGet, path, nil, http.StatusOK)
	if _, exposed := read.body["is_test"]; exposed || read.etag != marked.etag {
		t.Fatal("previous process lost the revision or exposed a new field")
	}
	delete(body, "is_test")
	body["name"] = "changed-by-previous"
	updated := old.call(t.Context(), http.MethodPut, path, body, read.etag)
	if updated.err != nil || updated.status != http.StatusOK || updated.body["name"] != body["name"] ||
		updated.etag == marked.etag || updated.etag == "" {
		t.Fatalf("previous PUT after expansion: status %d, %v", updated.status, updated.err)
	}
	again := next.request(t, http.MethodGet, path, nil, http.StatusOK)
	if again.body["is_test"] != true || again.body["name"] != body["name"] || again.etag != updated.etag ||
		!scalar[bool](f, "SELECT is_test AND name=$3 FROM destinations WHERE org_id=$1 AND public_id=$2", f.org, id, body["name"]) {
		t.Fatal("previous PUT lost the mark")
	}
	next.request(t, http.MethodPost, preview, input, http.StatusConflict)
	t.Logf("ordinary %s, marked %s, old GET/PUT 200, retained is_test=true %s, old confirmation 409",
		first.etag, marked.etag, updated.etag)
	return updated.etag
}

func (f *fixture) editorClosed(next api, replica, id string, profiles bool, staged *editorOperation) {
	t := f.t
	t.Helper()
	me := next.request(t, http.MethodGet, "/api/v1/me", nil, http.StatusOK).body
	if me["message_tests_ready"] != false || me["message_profiles_ready"] != profiles ||
		!scalar[bool](f, `SELECT NOT u.editor_ready AND (u.phase='active')=$3
			AND r.message_profile_phase=3 AND h.registered
			AND (u.editor_since IS NULL AND NOT $4::boolean OR
				u.phase='active' AND isfinite(u.editor_since) AND u.editor_since <= r.refreshed_at)
			FROM message_profile_upgrade u JOIN replicas r ON r.replica_id=$2
			CROSS JOIN message_profile_drain h WHERE u.org_id=$1 AND h.singleton`,
			f.org, replica, profiles, previous.previousSchema() == profileSchema) {
		t.Fatalf("expected editor gate closed and Message profile readiness=%t for %s", profiles, replica)
	}
	// Use a checked target and a real built-in, even during backfill. An
	// invalid body could be refused by validation before reaching the gate.
	in := object{"destination_id": id, "editor_id": "upgrade"}
	proof := next.request(t, http.MethodPost, "/api/v1/message-test-targets/preview", in, http.StatusOK)
	in["confirmation"], in["acknowledge_ordinary"] = proof.body["confirmation"], true
	in["draft"] = object{"channel": "bridge", "source": object{"example": "single_alert"},
		"profile_id": scalar[string](f, "SELECT public_id FROM message_profiles WHERE org_id=$1 AND system_key='compact'", f.org)}
	next.request(t, http.MethodPost, "/api/v1/message-test-sessions", in, http.StatusNotImplemented)
	checkEditorExpansion(t, f.pool, editorSchema)
	want := 0
	if staged != nil {
		want = 1
		next.request(t, http.MethodPost, staged.path(), staged.body, http.StatusNotImplemented)
		staged.waiting(f)
	}
	if scalar[int](f, `SELECT count(*) FROM message_test_sessions WHERE org_id=$1`, f.org) != want ||
		scalar[int](f, `SELECT count(*) FROM message_test_operations WHERE org_id=$1`, f.org) != want ||
		scalar[int](f, `SELECT count(*) FROM message_test_posts WHERE org_id=$1`, f.org) != 0 ||
		f.deliverySnapshot().calls[1] != 0 || len(f.h.InProcess.Bridge.Messages()) != 0 ||
		scalar[int](f, "SELECT count(*) FROM thread_replies WHERE org_id=$1", f.org) != 0 ||
		scalar[int](f, "SELECT count(*) FROM audit_log WHERE org_id=$1 AND action='destination.tested'", f.org) != 0 {
		t.Fatal("editor checks caused a messenger write, Thread reply or Destination test")
	}
	t.Logf("support=3 profiles_ready=%t editor_ready=false accepted=%d starts=0 bridge sends=0", profiles, want)
}

// TestEditorUpgrade starts with real old work, a successful Publication
// and a second one waiting after a 429. The old API remains in use across
// expansion and a candidate restart. Only the dev clock advances the retry.
func TestEditorUpgrade(t *testing.T) {
	forUpgradePair(t, false, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, oldID := f.start(previous, true)
		start := previous.previousSchema()
		checkSchema(t, f.pool, start)
		checkEditorExpansion(t, f.pool, start)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		profiles := start == profileSchema
		oldSupport := 0
		if profiles {
			oldSupport = 2
			f.until("C-44 activation before expansion", func() bool { return f.profileStatus(a)["phase"] == "active" })
			if a.request(t, http.MethodGet, "/api/v1/me", nil, http.StatusOK).body["message_profiles_ready"] != true {
				t.Fatal("previous Message profiles not ready")
			}
		}
		id := f.bridgeDestination(a)
		path := "/api/v1/destinations/" + id
		original := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		if _, exposed := original.body["is_test"]; exposed || original.etag == "" {
			t.Fatal("unexpected previous Destination shape")
		}
		before := f.seed(a, old, oldID)
		checkSchema(t, f.pool, start)
		current, currentID := f.start(candidate, false)
		checkSchema(t, f.pool, schemaTip(t))
		next := a
		next.base = current.App
		if !old.Running() || !slices.Contains(f.registrations(), oldID) ||
			scalar[int](f, "SELECT message_profile_phase FROM replicas WHERE replica_id=$1", oldID) != oldSupport {
			t.Fatalf("lost previous support %d during expansion", oldSupport)
		}
		if !profiles {
			f.waitForPresentations(next)
		}
		f.editorClosed(next, currentID, id, profiles, nil)
		tag := f.markAcrossVersions(a, next, id, original)
		if f.observe("mixed marker writes", 1, 201, 429) != before || f.updates() != 0 {
			t.Fatal("marker writes changed old work")
		}
		staged := f.stageEditor(next, id, current.Internal)
		f.editorClosed(next, currentID, id, profiles, staged)
		current.Interrupt(t)
		current.WaitExit(t)
		if !slices.Equal(f.registrations(), []string{oldID}) || a.request(t, http.MethodGet, path, nil, http.StatusOK).etag != tag {
			t.Fatal("previous API did not remain usable without the candidate")
		}
		staged.waiting(f)
		resumed, newID := f.start(candidate, false)
		next.base = resumed.App
		checkSchema(t, f.pool, editorSchema)
		d := next.request(t, http.MethodGet, path, nil, http.StatusOK)
		if d.body["is_test"] != true || d.etag != tag || d.body["name"] != "changed-by-previous" ||
			f.observe("candidate restart", 1, 201, 429) != before {
			t.Fatal("restart lost previous work or the marker")
		}
		f.editorClosed(next, newID, id, profiles, staged)
		refresh := scalar[time.Time](f, "SELECT refreshed_at FROM replicas WHERE replica_id=$1", oldID)
		old.Interrupt(t)
		old.WaitExit(t)
		if !slices.Equal(f.registrations(), []string{newID}) ||
			!scalar[bool](f, "SELECT editor_legacy_at >= $1 FROM message_profile_drain WHERE singleton", refresh) {
			t.Fatal("old registration or its removal was not recorded")
		}
		if !profiles {
			f.finishActivationDrain(next)
		}
		(api{base: resumed.Internal}).request(t, http.MethodPost, devmode.ClockPath, object{"advance_seconds": 125}, http.StatusOK)
		f.until("candidate retry of the previous delivery", func() bool {
			return f.pending() == 0 && slices.Equal(f.sends(), []int{201, 429, 201})
		})
		f.observe("original work finished", 0, 201, 429, 201)
		if !scalar[bool](f, `SELECT EXISTS(SELECT FROM upgrade_claims old JOIN upgrade_claims next
			ON next.org_id=$1 AND next.delivery_id=old.delivery_id AND next.seq>old.seq
			WHERE old.org_id=$1 AND old.owner=$2 AND next.owner=$3)`, f.org, oldID, newID) ||
			f.updates() != 0 || scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1", f.org) != 2 {
			t.Fatal("expected a handover of the same delivery and no extra work")
		}
		f.editorClosed(next, newID, id, true, staged)
		// A registration while backfilling cannot start the editor's
		// own interval. Register again after the profile phase commits.
		resumed.Interrupt(t)
		resumed.WaitExit(t)
		staged.waiting(f)
		active, owner := f.start(candidate, false)
		next.base = active.App
		f.editorClosed(next, owner, id, true, staged)
		staged.resume(f, next, owner)
	})
}

type editorOperation struct {
	session, operation string
	body               object
}

func (op *editorOperation) path() string {
	return "/api/v1/message-test-sessions/" + op.session + "/operations"
}

// Stage the committed acceptance of a real request in this disposable
// database. The installation gate remains closed throughout. The candidate
// will have to validate every field again through its ordinary API.
func (f *fixture) stageEditor(next api, destination, internal string) *editorOperation {
	t, ctx := f.t, f.t.Context()
	t.Helper()
	f.exec(`CREATE TABLE editor_starts(org_id bigint, op text, owner text, deadline timestamptz);
		CREATE FUNCTION observe_editor_start() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			INSERT INTO editor_starts VALUES (NEW.org_id,NEW.public_id,NEW.started_by,NEW.claim_until);
			RETURN NEW;
		END; $$;
		CREATE TRIGGER observe_editor_start AFTER UPDATE OF state ON message_test_operations
			FOR EACH ROW WHEN (NEW.state='started') EXECUTE FUNCTION observe_editor_start()`)
	const editor = "upgrade"
	proof := next.request(t, http.MethodPost, "/api/v1/message-test-targets/preview",
		object{"editor_id": editor, "destination_id": destination}, 200).body
	if proof["is_test"] != true || proof["chat_id"] != fakebridge.ChannelAlerts {
		t.Fatal("expected the checked synthetic Bridge Destination")
	}
	actor := audit.User(scalar[int64](f, "SELECT id FROM users WHERE org_id=$1 AND source='bootstrap'", f.org),
		scalar[string](f, "SELECT public_id FROM users WHERE org_id=$1 AND source='bootstrap'", f.org))
	if next.request(t, http.MethodGet, "/api/v1/me", nil, 200).body["user"].(object)["id"] != actor.PublicID {
		t.Fatal("staged actor differs from the signed-in user")
	}
	profile := scalar[string](f, "SELECT public_id FROM message_profiles WHERE org_id=$1 AND system_key='compact'", f.org)
	op := &editorOperation{session: publicid.New(publicid.MessageTestSession), operation: publicid.New(publicid.MessageTestOperation),
		body: object{"editor_id": editor, "slot": "root", "operation_key": "upgrade-publication", "intent": "create",
			"root_generation": 0, "slot_revision": 0, "draft": object{"channel": "bridge", "profile_id": profile,
				"destination_id": destination, "source": object{"example": "single_alert"}}}}
	encode := func(value any) []byte {
		t.Helper()
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var input gen.MessageTestOperationInput
	if err := json.Unmarshal(encode(op.body), &input); err != nil {
		t.Fatal(err)
	}
	request, content := sha256.Sum256(encode(input)), sha256.Sum256(encode(input.Draft))
	now, err := time.Parse(time.RFC3339Nano, (api{base: internal}).request(t, http.MethodGet, devmode.ClockPath, nil, 200).body["now"].(string))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := keyring.Load(ctx, keyring.Env{Keys: devmode.DevelopmentKey, Source: keyring.SecretKeysVar}, true)
	if err != nil {
		t.Fatal("load the published development key")
	}
	keyID := keys.KeyIDs()[0]
	conns := connections.New(connections.Config{OrgID: f.org, Keyring: keys, BridgeRoute: devmode.BridgeRoute})
	address := netip.MustParseAddr("127.0.0.1")
	access := messageprofiles.DraftAccess{Channel: "bridge", Chat: fakebridge.ChannelAlerts, Profile: profile,
		Required:            []string{"templates:preview", "destinations:test", "message-profiles:read", "destinations:read"},
		ProfileVersion:      scalar[int64](f, "SELECT version FROM message_profiles WHERE org_id=$1 AND public_id=$2", f.org, profile),
		OrganizationVersion: scalar[int64](f, "SELECT version FROM organizations WHERE id=$1", f.org), Rules: map[string]int64{}}
	writer := audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), clock.NewManual(now))
	err = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		d, err := q.LockMessageTestDestination(ctx, dbgen.LockMessageTestDestinationParams{OrgID: f.org, PublicID: destination})
		if err != nil {
			return err
		}
		conn, err := q.LockMessageTestConnection(ctx, dbgen.LockMessageTestConnectionParams{
			OrgID: f.org, ConnectionID: d.ConnectionID.Int64, Channel: d.Type})
		if err != nil {
			return err
		}
		c, _, err := conns.MessageTestConnection(ctx, tx, conn, keyID, false)
		if err != nil {
			return err
		}
		if c.Address != f.h.Fakes.Bridge || c.PublicID != proof["connection_id"] || c.Proxied || d.BridgeChannelID.String != access.Chat {
			t.Fatal("staged binding does not point at the checked local fake")
		}
		// Mirror verifyBinding's typed payload. Bridge v1 identifies the
		// bot by the private tag from MessageTestConnection alone.
		type binding struct {
			Destination dbgen.LockMessageTestDestinationRow
			Connection  connections.TestBinding
		}
		name, _ := proof["chat_name"].(string)
		data := encode(struct {
			Organization                                     int64
			Binding                                          binding
			Bot                                              struct{ ID, UserID, AppID string }
			Team, Chat, Discussion, ChatName, DiscussionName string
		}{Organization: f.org, Binding: binding{d, c}, Chat: access.Chat, ChatName: name})
		mac, err := keys.SignWith(keyring.PurposeMessageTestTarget, keyID, append(data, string(c.Bot)...))
		if err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(base64.RawURLEncoding.EncodeToString(mac)))
		access.DestinationID, access.DestinationVersion = d.ID, d.Version
		access.ConnectionID, access.ConnectionVersion = c.ID, c.Version
		s, err := q.CreateMessageTestSession(ctx, dbgen.CreateMessageTestSessionParams{
			OrgID: f.org, PublicID: op.session, ActorKind: string(actor.Kind), ActorID: actor.ID, EditorID: editor,
			DestinationID: d.ID, DestinationPublicID: d.PublicID, DestinationVersion: d.Version, ConnectionID: c.ID,
			ConnectionVersion: c.Version, Channel: d.Type, ChatID: access.Chat, BindingKeyID: keyID,
			BindingDigest: digest[:], SourceAccess: encode(access), Now: now})
		if err != nil {
			return err
		}
		_, err = q.AcceptMessageTestOperation(ctx, dbgen.AcceptMessageTestOperationParams{
			OrgID: f.org, SessionID: s.ID, PublicID: op.operation, OperationKey: input.OperationKey, Intent: "create", Slot: "root",
			RequestDigest: request[:], ContentDigest: content[:], SourceAccess: s.SourceAccess, Now: now,
			AuditContext: encode(object{"actor": actor, "transport": audit.TransportUI, "address": address})})
		if err != nil {
			return err
		}
		return writer.Record(ctx, audit.NewStore(tx), audit.Entry{OrgID: f.org, Actor: actor, Transport: audit.TransportUI,
			Action: "message_test.accepted", SourceAddress: address, Resource: audit.Resource{Type: "destination", PublicID: destination},
			Details: object{"operation_id": op.operation, "slot": "root", "intent": "create", "state": "accepted", "reason": ""}})
	})
	if err != nil {
		t.Fatal(err)
	}
	op.waiting(f)
	return op
}

func (op *editorOperation) waiting(f *fixture) {
	f.t.Helper()
	if !scalar[bool](f, `SELECT o.state='accepted' AND o.started_by IS NULL AND o.started_at IS NULL
		AND o.claim_until IS NULL AND o.finished_at IS NULL AND o.post_id IS NULL AND o.operation_key=$4
		AND s.root_revision=0 AND s.root_generation=0 AND NOT EXISTS(SELECT FROM editor_starts WHERE org_id=$1)
		AND (SELECT count(*) FROM audit_log WHERE org_id=$1 AND details->>'operation_id'=$2
			AND action='message_test.accepted')=1
		FROM message_test_operations o JOIN message_test_sessions s ON s.org_id=$1 AND s.id=o.session_id
		WHERE o.org_id=$1 AND o.public_id=$2 AND s.public_id=$3`, f.org, op.operation, op.session, op.body["operation_key"]) ||
		f.deliverySnapshot().calls[1] != 0 || len(f.h.InProcess.Bridge.Messages()) != 0 {
		f.t.Fatal("editor operation changed without the authorized repeat")
	}
	f.t.Logf("operation=%s accepted owner=none starts=0 bridge calls=0", op.operation)
}

func (op *editorOperation) resume(f *fixture, next api, owner string) {
	t := f.t
	t.Helper()
	if !scalar[bool](f, "SELECT isfinite(editor_since) AND NOT editor_ready FROM message_profile_upgrade WHERE org_id=$1", f.org) {
		t.Fatal("restart lost the full editor interval")
	}
	barrier := f.hold("SELECT org_id FROM message_profile_upgrade WHERE org_id=$1 FOR KEY SHARE", f.org)
	seconds := int(keyring.LiveExpiry.Seconds()) + 1
	f.exec("UPDATE message_profile_upgrade SET editor_since=editor_since-make_interval(secs=>$2) WHERE org_id=$1", f.org, seconds)
	f.exec("UPDATE message_profile_drain SET editor_legacy_at=editor_legacy_at-make_interval(secs=>$1) WHERE registered", seconds)
	op.waiting(f)
	barrier.release()
	f.until("editor activation by the existing presentation poll", func() bool {
		return next.request(t, http.MethodGet, "/api/v1/me", nil, 200).body["message_tests_ready"] == true
	})
	op.waiting(f)
	read := op.path() + "/" + op.operation + "?editor_id=upgrade"
	if next.request(t, http.MethodGet, read, nil, 200).body["state"] != "accepted" {
		t.Fatal("expected the staged operation before dispatch")
	}
	op.waiting(f)
	before := f.deliverySnapshot()
	sent := next.request(t, http.MethodPost, op.path(), op.body, 200).body
	if sent["id"] != op.operation || sent["state"] != "succeeded" || sent["session_id"] != op.session ||
		!reflect.DeepEqual(sent, next.request(t, http.MethodPost, op.path(), op.body, 200).body) ||
		!reflect.DeepEqual(sent, next.request(t, http.MethodGet, read, nil, 200).body) {
		t.Fatal("authorized repeat lost the original operation or its confirmed result")
	}
	after := f.deliverySnapshot()
	posts := f.h.InProcess.Bridge.Messages()
	if before.work != after.work || before.calls[0] != after.calls[0] || after.calls[1] != 1 || len(posts) != 1 ||
		posts[0].Bot != 2 || posts[0].ChannelID != fakebridge.ChannelAlerts || posts[0].Envelope.Kind != "test" ||
		posts[0].Deleted || !scalar[bool](f, `SELECT o.state='succeeded' AND o.started_by=$3 AND o.finished_at IS NOT NULL
		AND p.message_id=$4 AND p.slot='root' AND p.root_generation=1 AND p.revision=1
		AND (SELECT count(*) FROM editor_starts WHERE org_id=$1)=1
		AND EXISTS(SELECT FROM editor_starts WHERE org_id=$1 AND op=$2 AND owner=$3 AND deadline IS NOT NULL)
		AND (SELECT count(*) FROM audit_log WHERE org_id=$1 AND details->>'operation_id'=$2
			AND action='message_test.finished' AND details->>'state'='succeeded')=1
		FROM message_test_operations o JOIN message_test_posts p ON p.org_id=$1 AND p.session_id=o.session_id AND p.id=o.post_id
		WHERE o.org_id=$1 AND o.public_id=$2`, f.org, op.operation, owner, posts[0].ID) {
		t.Fatal("expected one start by the current replica and one confirmed synthetic Bridge publication")
	}
	for _, r := range f.h.InProcess.Bridge.Requests() {
		if r.Method == http.MethodPost && r.Path == "/v1/messages" &&
			(http.Header(r.Headers).Get("Idempotency-Key") != op.operation || r.Status != 201) {
			t.Fatal("unexpected Bridge request identity or status")
		}
	}
	t.Logf("operation=%s succeeded owner=%s starts=1 bridge calls=1", op.operation, owner)
}
