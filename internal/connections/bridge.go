// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package connections

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/proxyconf"
)

// TypeBridge is the type of a Bridge Connection (C-22.FR-1): a bot of a messenger that a bridge speaks the Bridge
// protocol for.
const TypeBridge = "bridge"

// The event delivery modes of a Bridge Connection (C-22.FR-1); connection.bridge.event_delivery is poll.
const (
	EventDeliveryPoll = bridge.EventDeliveryPoll
	EventDeliveryPush = bridge.EventDeliveryPush
)

// The default limiter of a Bridge Connection (connection.bridge.limiter): 10 requests per second.
const (
	BridgeDefaultLimit      = 10
	BridgeDefaultPerSeconds = 1
)

// The steps of the check of a Bridge Connection (C-22.FR-2).
const (
	StepInfo          = "info"
	StepEventDelivery = "event_delivery"
)

// WarningPushSecretTooShort is the warning of a Bridge Connection in push mode whose stored push secret has a key
// shorter than bridge.MinPushSecretBytes, saved before Muster refused one: it keeps working, and a new push secret ends
// the warning.
const WarningPushSecretTooShort = "push_secret_too_short"

// HintPushSecretTooShort is what muster doctor says of a Bridge Connection with WarningPushSecretTooShort.
const HintPushSecretTooShort = "the push secret is shorter than 24 bytes: set a new one, whsec_ followed by the " +
	"base64 of 24 to 64 random bytes, on the Connection and on the bridge"

const fieldPushSecret = "connections.bridge_push_secret"

// bridgeEventLockClass is the first key of the transaction advisory lock of the claim of one Bridge event, whose second
// key is hashtext of the Connection's id and the event id: HandleEventOnce holds it while the event is handled, so
// that a second copy of the event waits for the first and then finds its id recorded. The classes 0x6d75_0001 to
// 0x6d75_0006 are taken (internal/auth, internal/db, internal/delivery).
const bridgeEventLockClass int32 = 0x6d75_0007

// BridgeCallbackURL is where a bridge in push mode posts the events of the Connection publicID: MUSTER_INGEST_URL
// followed by /api/v1/callbacks/bridge/<public_id> (C-22.FR-1).
func (s *Service) BridgeCallbackURL(publicID string) string {
	base := ""
	if s.cfg.IngestURL != nil {
		base = strings.TrimSuffix(s.cfg.IngestURL.String(), "/")
	}
	return base + bridge.CallbackPath + publicID
}

// checkBridgeAddress validates and normalizes where a Bridge Connection calls (C-22.FR-1): its base URL, stored
// without its trailing slashes, and its event delivery mode.
func checkBridgeAddress(in *Input) error {
	in.ServerURL, in.BotAPIBaseURL, in.UpdateMode = "", "", ""
	base, err := bridge.ParseBaseURL(in.BridgeBaseURL)
	if err != nil {
		return &FieldError{Pointer: "/base_url", Code: CodeInvalidFormat,
			Detail: "The base URL is not an absolute http or https URL without user information, query or fragment."}
	}
	in.BridgeBaseURL = base
	if in.EventDelivery != EventDeliveryPoll && in.EventDelivery != EventDeliveryPush {
		return &FieldError{Pointer: "/event_delivery", Code: CodeInvalidFormat,
			Detail: "The event delivery mode is not poll or push."}
	}
	return nil
}

// checkPushSecret validates the push secret of the Bridge Connection in, saved over stored (nil on a creation): push
// event delivery needs one, sent now or stored, in the Standard Webhooks form, whsec_ followed by the base64 of at
// least bridge.MinPushSecretBytes; poll takes none, and its save clears the stored one. Only a push secret sent now is
// checked: a stored one shorter than the minimum, saved before it, is kept and reported with
// WarningPushSecretTooShort. The detail never shows the value.
func checkPushSecret(in Input, stored *Connection) error {
	p := in.PushSecret
	if in.EventDelivery != EventDeliveryPush {
		if p.Given && !p.Null {
			return &FieldError{Pointer: "/push_secret", Code: CodeUnsupported,
				Detail: "Only push event delivery takes a push secret."}
		}
		return nil
	}
	switch {
	case p.Null, !p.Given && (stored == nil || !stored.PushSecret.Set):
		return &FieldError{Pointer: "/push_secret", Code: CodeRequired,
			Detail: "Push event delivery needs a push secret."}
	case p.Given && !bridge.ValidPushSecret(p.Value):
		return &FieldError{Pointer: "/push_secret", Code: CodeInvalidFormat,
			Detail: "The push secret is not whsec_ followed by base64 of at least 24 bytes."}
	}
	return nil
}

// withBridgeWarnings adds WarningPushSecretTooShort to the Bridge Connection c of row in push mode when its stored
// push secret is shorter than bridge.MinPushSecretBytes. A push secret that cannot be opened adds nothing here: the
// check, muster doctor and the push callback report it.
func (s *Service) withBridgeWarnings(c Connection, row dbgen.GetConnectionRow) Connection {
	if row.Type != TypeBridge || row.BridgeEventDelivery.String != EventDeliveryPush || s.cfg.Keyring == nil {
		return c
	}
	if short, err := s.pushSecretTooShort(row); err == nil && short {
		c.Warnings = append(c.Warnings, WarningPushSecretTooShort)
	}
	return c
}

// pushSecretTooShort reports whether the stored push secret of the Bridge Connection row is set and shorter than
// bridge.MinPushSecretBytes.
func (s *Service) pushSecretTooShort(row dbgen.GetConnectionRow) (bool, error) {
	stored := storedPushSecret(row)
	if !stored.Set() {
		return false, nil
	}
	v, err := s.cfg.Keyring.OpenSecret(fieldPushSecret, stored)
	if err != nil {
		return false, fmt.Errorf("open the push secret of the connection %s: %w", row.PublicID, err)
	}
	return !bridge.ValidPushSecret(v), nil
}

// pushSecret applies the push secret of in to the stored one at now: the one sent in push event delivery, none
// otherwise. It returns the field to store and whether it changed.
func (s *Service) pushSecret(in Input, stored keyring.StoredSecret, now time.Time) (keyring.StoredSecret, bool,
	error) {
	if in.Type != TypeBridge || in.EventDelivery != EventDeliveryPush {
		return s.cfg.Keyring.ApplySecret(fieldPushSecret, stored, keyring.Clear, now)
	}
	return s.cfg.Keyring.ApplySecret(fieldPushSecret, stored, in.PushSecret, now)
}

func storedPushSecret(r dbgen.GetConnectionRow) keyring.StoredSecret {
	s := keyring.StoredSecret{Ciphertext: r.BridgePushSecretCiphertext, KeyID: r.BridgePushSecretKeyID.String}
	if r.BridgePushSecretUpdatedAt.Valid {
		at := r.BridgePushSecretUpdatedAt.Time.UTC()
		s.UpdatedAt = &at
	}
	return s
}

var (
	_ bridge.Targets     = (*Service)(nil)
	_ bridge.Connections = (*Service)(nil)
)

// bridgeEventQueries are the queries of the events of Bridge Connections, part of Queries: the Connections to poll,
// the cursor of their events, and the claim, the record and the pruning of event ids.
type bridgeEventQueries interface {
	ListBridgePollingConnections(ctx context.Context, orgID int64) ([]dbgen.ListBridgePollingConnectionsRow, error)
	StoreBridgeEventsCursor(ctx context.Context, arg dbgen.StoreBridgeEventsCursorParams) (int64, error)
	LockBridgeEvent(ctx context.Context, arg dbgen.LockBridgeEventParams) error
	BridgeEventSeen(ctx context.Context, arg dbgen.BridgeEventSeenParams) (bool, error)
	RecordBridgeEvent(ctx context.Context, arg dbgen.RecordBridgeEventParams) error
	PruneBridgeEventsSeen(ctx context.Context, arg dbgen.PruneBridgeEventsSeenParams) (int64, error)
}

// cachedBridge is the Bridge client of a version of a Connection.
type cachedBridge struct {
	version int64
	client  *bridge.Client
}

// bridgeClient builds the client of the stored Bridge Connection row, with its decrypted token, push secret and proxy
// password; the bridge knows the push secret too, so the client masks it like the token. Its requests go to the
// Request log of the Connection.
func (s *Service) bridgeClient(row dbgen.GetConnectionRow) (*bridge.Client, error) {
	token, err := s.cfg.Keyring.OpenSecret(fieldBotToken, storedToken(row))
	if err != nil {
		return nil, fmt.Errorf("open the token of the connection %s: %w", row.PublicID, err)
	}
	pushSecret, err := s.cfg.Keyring.OpenSecret(fieldPushSecret, storedPushSecret(row))
	if err != nil {
		return nil, fmt.Errorf("open the push secret of the connection %s: %w", row.PublicID, err)
	}
	password, err := s.cfg.Keyring.OpenSecret(fieldProxyPassword, storedPassword(row))
	if err != nil {
		return nil, fmt.Errorf("open the proxy password of the connection %s: %w", row.PublicID, err)
	}
	p, err := proxyconf.Parse(row.Proxy)
	if err != nil {
		return nil, err
	}
	return bridge.NewClient(bridge.Network(s.cfg.Network), bridge.Settings{BaseURL: row.BridgeBaseUrl.String,
		Token: token, PushSecret: pushSecret, Proxy: p.Outbound(password),
		Owner: outbound.Owner{Connection: row.ID, PublicID: row.PublicID}, Route: s.cfg.BridgeRoute, Business: s.cfg.Clocks.Business})
}

// cachedBridgeClient is the Bridge client of the Connection id at version for delivery, built again when the version
// changed; the checks and muster doctor build their own.
func (s *Service) cachedBridgeClient(id, version int64, build func() (*bridge.Client, error)) (*bridge.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cc, ok := s.bridgeClients[id]; ok && cc.version == version {
		return cc.client, nil
	}
	c, err := build()
	if err != nil {
		return nil, err
	}
	s.bridgeClients[id] = cachedBridge{version: version, client: c}
	return c, nil
}

// forgetBridgeClient drops the cached Bridge client and the info kept in memory of the deleted Connection id.
func (s *Service) forgetBridgeClient(id int64) {
	s.mu.Lock()
	delete(s.bridgeClients, id)
	s.mu.Unlock()
	s.info.Forget(id)
}

// BridgeTarget is where the Bridge Destination destinationID posts, for the Bridge delivery (bridge.Targets): its
// channel id and its Connection with the protocol client, kept until the Connection changes. A deleted Destination
// still has one, for its final edit. A Destination that is unknown or not a Bridge one, or whose Connection is deleted
// or not a Bridge Connection, is bridge.ErrNoTarget.
func (s *Service) BridgeTarget(ctx context.Context, destinationID int64) (bridge.Target, error) {
	r, err := s.cfg.Store.GetBridgeDestinationTarget(ctx, dbgen.GetBridgeDestinationTargetParams{OrgID: s.cfg.OrgID,
		DestinationID: destinationID})
	if errors.Is(err, pgx.ErrNoRows) {
		return bridge.Target{}, bridge.ErrNoTarget
	}
	if err != nil {
		return bridge.Target{}, fmt.Errorf("read the connection of the destination %d: %w", destinationID, err)
	}
	if r.Type != TypeBridge {
		return bridge.Target{}, bridge.ErrNoTarget
	}
	row := dbgen.GetConnectionRow{ID: r.ID, PublicID: r.PublicID, Type: r.Type, Name: r.Name,
		BridgeBaseUrl: r.BridgeBaseUrl, BotTokenCiphertext: r.BotTokenCiphertext, BotTokenKeyID: r.BotTokenKeyID,
		BotTokenUpdatedAt: r.BotTokenUpdatedAt, BridgePushSecretCiphertext: r.BridgePushSecretCiphertext,
		BridgePushSecretKeyID: r.BridgePushSecretKeyID, BridgePushSecretUpdatedAt: r.BridgePushSecretUpdatedAt,
		Proxy: r.Proxy, ProxyPasswordCiphertext: r.ProxyPasswordCiphertext, ProxyPasswordKeyID: r.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: r.ProxyPasswordUpdatedAt, Version: r.Version}
	c, err := s.cachedBridgeClient(r.ID, r.Version, func() (*bridge.Client, error) { return s.bridgeClient(row) })
	if err != nil {
		return bridge.Target{}, err
	}
	return bridge.Target{Conn: bridge.Conn{ID: r.ID, PublicID: r.PublicID, Version: r.Version, Client: c},
		ChannelID: r.BridgeChannelID.String}, nil
}

// BridgeConnection is the Bridge Connection id with its client, kept until the Connection changes, for the
// notifications of a Notification gateway (bridge.Targets); an id that names no Bridge Connection that is not deleted
// is bridge.ErrNoTarget.
func (s *Service) BridgeConnection(ctx context.Context, connectionID int64) (bridge.Conn, error) {
	row, err := s.cfg.Store.GetConnection(ctx, dbgen.GetConnectionParams{OrgID: s.cfg.OrgID,
		ID: pgtype.Int8{Int64: connectionID, Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Type != TypeBridge) {
		return bridge.Conn{}, bridge.ErrNoTarget
	}
	if err != nil {
		return bridge.Conn{}, fmt.Errorf("read the connection %d: %w", connectionID, err)
	}
	c, err := s.cachedBridgeClient(row.ID, row.Version, func() (*bridge.Client, error) { return s.bridgeClient(row) })
	if err != nil {
		return bridge.Conn{}, err
	}
	return bridge.Conn{ID: row.ID, PublicID: row.PublicID, Version: row.Version, Client: c}, nil
}

// BridgeRoles are the roles of a Bridge Connection from its stored info (C-30.FR-1): messenger while the info is null
// or declares none; nil for a Connection of another type.
func (c Connection) BridgeRoles() []string {
	if c.Type != TypeBridge {
		return nil
	}
	return bridge.StoredRoles(c.BridgeInfo)
}

// GatewayOnly reports whether the Connection publicID is a Bridge Connection whose stored info declares roles without
// messenger, a Notification gateway that cannot be a Destination (C-30.FR-1), for the Destination write path; an
// unknown, deleted or other Connection is not, and the Destination check names it.
func (s *Service) GatewayOnly(ctx context.Context, publicID string) (bool, error) {
	row, err := s.row(ctx, s.cfg.Store, publicID)
	if errors.Is(err, ErrNotFound) || (err == nil && row.Type != TypeBridge) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !slices.Contains(bridge.StoredRoles(row.BridgeInfo), bridge.RoleMessenger), nil
}

// CheckDemo runs the check of the demo Bridge Connection name at the start of `muster dev`, so that its stored info,
// and so its roles, are current without a person checking it (C-30.FR-1); a Connection of that name that does not
// exist or is not a Bridge Connection is left alone. Only a failed read of the Connection is an error, which ends the
// start; a check that fails or cannot run — the bridge does not answer, no limiter token within the budget — is
// logged as demo_check_failed and the start goes on: its requests are in the Request log, and the next check reads
// info again.
func (s *Service) CheckDemo(ctx context.Context, name string) error {
	id, err := s.cfg.Store.FindConnectionByName(ctx, dbgen.FindConnectionByNameParams{OrgID: s.cfg.OrgID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the demo connection %s: %w", name, err)
	}
	row, err := s.cfg.Store.GetConnection(ctx, dbgen.GetConnectionParams{OrgID: s.cfg.OrgID,
		ID: pgtype.Int8{Int64: id, Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Type != TypeBridge) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the demo connection %s: %w", name, err)
	}
	res, err := s.Check(ctx, row.PublicID, nil)
	reason := ""
	switch {
	case err != nil:
		reason = err.Error()
	case !res.OK:
		for _, st := range res.Steps {
			if !st.OK && !st.Skipped {
				reason = strings.TrimSpace(st.Name + ": " + st.Code + " " + st.Message)
				break
			}
		}
	}
	if err != nil || !res.OK {
		s.cfg.Log.Log(ctx, logging.DemoCheckFailed, logging.F("connection", row.PublicID),
			logging.F("error", reason))
	}
	return nil
}

// BridgeInfo is the info of the Bridge Connection conn for the Bridge delivery (bridge.Targets): Muster's copy, through
// the InfoCache, read again through conn's client in class when it is older than bridge.info_max_age.
func (s *Service) BridgeInfo(ctx context.Context, conn bridge.Conn, class outbound.Class) (bridge.Info, bridge.Result) {
	return s.info.Info(ctx, conn, class)
}

// checkBridge runs the check of the Bridge Connection row (C-22.FR-2) on the interactive path, limited by the
// Connection: the step info reads getInfo again through the InfoCache, which stores, keeps and logs what it read; the
// step event_delivery then checks that the bridge offers the Connection's event delivery mode, and is skipped when
// info failed. The info read is stored also when event_delivery fails. A failure of info carries the code the
// protocol names or that of delivery.FailureCode, with the bridge's masked text.
func (s *Service) checkBridge(ctx context.Context, row dbgen.GetConnectionRow, baseURL *string) (CheckResult,
	error) {
	if baseURL != nil {
		return CheckResult{}, &FieldError{Pointer: "/base_url", Code: CodeUnsupported,
			Detail: "Only a Telegram Connection takes an unsaved base URL."}
	}
	c, err := s.bridgeClient(row)
	if err != nil {
		return CheckResult{}, err
	}
	read, err := s.refreshInfo(ctx, row, c)
	if err != nil {
		return CheckResult{}, err
	}
	if read.stored != nil {
		return CheckResult{}, read.stored
	}
	// The step info read the bridge as a probe of a Broken Notification gateway does: its success ends the state
	// (C-30.FR-8), whatever the step event_delivery says.
	if read.result.OK() && row.GatewayBrokenSince.Valid && s.cfg.Gateways.Checked != nil {
		if err := s.cfg.Gateways.Checked(ctx, row.ID); err != nil {
			return CheckResult{}, err
		}
	}
	return bridgeResult(read.info, read.result, read.latency, c.Via(), row.BridgeEventDelivery.String), nil
}

// infoRead is a read of the info of a Bridge Connection: the info, how the read ended, its latency on the real clock,
// and stored, a failure of the store of a fresh read.
type infoRead struct {
	info    bridge.Info
	result  bridge.Result
	latency time.Duration
	stored  error
}

// refreshInfo reads the info of the Bridge Connection row again through its client c on the interactive path, limited
// by the Connection, through the InfoCache, which stores a fresh read for the version of row, keeps and logs it. The
// error is a call that did not run, such as no limiter token within the budget, a *delivery.LimitedError.
func (s *Service) refreshInfo(ctx context.Context, row dbgen.GetConnectionRow, c *bridge.Client) (infoRead, error) {
	conn := bridge.Conn{ID: row.ID, PublicID: row.PublicID, Version: row.Version, Client: c}
	var read infoRead
	id := row.ID
	if _, err := s.cfg.Interactive.Do(ctx, delivery.Subject{Connection: &id}, delivery.ReadOp(
		func(ctx context.Context, call delivery.Call) delivery.Outcome {
			start := s.cfg.Clocks.Real.Now()
			read.info, read.result, read.stored = s.info.Refresh(ctx, conn, call.Class)
			read.latency = s.cfg.Clocks.Real.Now().Sub(start)
			return read.result.Outcome()
		})); err != nil {
		return infoRead{}, err
	}
	return read, nil
}

// readSavedInfo reads the info of the Bridge Connection c right after a save created it or gave it a new base URL or
// bot token committed, as its check reads it (refreshInfo), so that a Connection's info is never unknown once it is
// saved (C-22.FR-2, #658): a call that depends on it, such as a Page through one of its Destinations, finds it. The
// read is stored only for the version saved, so that it never overwrites what a later save forgot. It returns c with
// the info stored. A read that fails or cannot run changes nothing, never fails the save, and is logged as
// bridge_info_read_failed; the read is in the Request log of the Connection, and its check reads info again.
func (s *Service) readSavedInfo(ctx context.Context, c Connection) Connection {
	failed := func(reason string) Connection {
		s.cfg.Log.Log(ctx, logging.BridgeInfoReadFailed, logging.F("connection", c.PublicID),
			logging.F("error", reason))
		return c
	}
	row, err := s.row(ctx, s.cfg.Store, c.PublicID)
	if errors.Is(err, ErrNotFound) {
		return c
	}
	if err != nil {
		return failed(err.Error())
	}
	// A later save changed the Connection meanwhile and reads info for its own version.
	if row.Version != c.Version {
		return c
	}
	client, err := s.bridgeClient(row)
	if err != nil {
		return failed(err.Error())
	}
	read, err := s.refreshInfo(ctx, row, client)
	switch {
	case err != nil:
		return failed(err.Error())
	case !read.result.OK():
		return failed(strings.TrimSpace(read.result.CheckCode() + " " + string(read.result.Error)))
	case read.stored != nil:
		return failed(read.stored.Error())
	}
	if row, err = s.row(ctx, s.cfg.Store, c.PublicID); err != nil || row.Version != c.Version {
		return c
	}
	if saved, err := connectionOf(row); err == nil {
		return saved
	}
	return c
}

// ProbeGateway is the probe of the Broken Notification gateway connectionID (gateways.Prober, C-30.FR-8): getInfo read
// afresh through its client in the delivery client class, stored as a check's read is; its outcome is classified as a
// delivery's. An id that names no Bridge Connection that is not deleted is Fatal, a failed read of it Transient, as a
// failed store of the info.
func (s *Service) ProbeGateway(ctx context.Context, connectionID int64) delivery.Outcome {
	conn, err := s.BridgeConnection(ctx, connectionID)
	switch {
	case errors.Is(err, bridge.ErrNoTarget):
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: outbound.Untrusted(bridge.ErrNoTarget.Error())}
	case err != nil:
		return delivery.Outcome{Kind: delivery.OutcomeTransient, Error: "the connection of the gateway could not be read"}
	}
	_, r, stored := s.info.Refresh(ctx, conn, outbound.ClassDelivery)
	if stored != nil {
		return delivery.Outcome{Kind: delivery.OutcomeTransient, Error: "the info of the gateway could not be stored"}
	}
	return r.Outcome()
}

// bridgeResult is the result of the check of a Bridge Connection in the event delivery mode mode from its step info —
// the info read, how the read ended, its latency and path via —: the step event_delivery checks that the bridge offers
// mode, and is skipped when info failed, whose failure carries the code the protocol names or that of
// delivery.FailureCode, with the bridge's masked text.
func bridgeResult(info bridge.Info, r bridge.Result, latency time.Duration, via, mode string) CheckResult {
	step := Step{Name: StepInfo, OK: r.OK(), Latency: latency, Via: via}
	if !r.OK() {
		step.Message, step.Code = string(r.Error), r.CheckCode()
		return CheckResult{Bridge: true, Steps: []Step{step, {Name: StepEventDelivery, Skipped: true, Via: via}}}
	}
	ok, code, message := bridge.EventDeliveryStep(info, mode)
	return CheckResult{OK: ok, Bridge: true, Info: info.Raw, Steps: []Step{step, {Name: StepEventDelivery, OK: ok,
		Via: via, Message: message, Code: code}}}
}

// CheckBridgeChannel runs the Destination check of a Bridge Destination being saved or checked, for the Destination
// write path (C-22.FR-3): checkChannel through the Bridge Connection that the check names, on the interactive path,
// with a client built for the check. checkChannel posts nothing to the channel, so only the Connection's limiter
// limits it: the Destination's bucket is for the sends and edits in its channel, which a check must neither starve nor
// wait for. A Connection that is missing, deleted or not a Bridge Connection is destinations.ErrUnknownConnection.
func (s *Service) CheckBridgeChannel(ctx context.Context, in destinations.BridgeChannelCheck) (
	destinations.BridgeChannelChecked, error) {
	row, err := s.row(ctx, s.cfg.Store, in.Connection)
	if errors.Is(err, ErrNotFound) || (err == nil && row.Type != TypeBridge) {
		return destinations.BridgeChannelChecked{}, destinations.ErrUnknownConnection
	}
	if err != nil {
		return destinations.BridgeChannelChecked{}, err
	}
	c, err := s.bridgeClient(row)
	if err != nil {
		return destinations.BridgeChannelChecked{}, err
	}
	conn := row.ID
	res, err := bridge.CheckDestination(ctx, c, bridge.Interactive(s.cfg.Interactive,
		delivery.Subject{Connection: &conn}), in.ChannelID)
	if err != nil {
		return destinations.BridgeChannelChecked{}, err
	}
	return destinations.BridgeChannelChecked{ConnectionID: row.ID, Check: res}, nil
}

// StoredInfo is the info that a read of the Bridge Connection conn stored, with when it was read (bridge.InfoStore);
// there is none for a Connection that is deleted or no longer at conn's version, or that was never read.
func (s *Service) StoredInfo(ctx context.Context, conn bridge.Conn) (bridge.Stored, bool, error) {
	r, err := s.cfg.Store.GetConnection(ctx, dbgen.GetConnectionParams{OrgID: s.cfg.OrgID,
		ID: pgtype.Int8{Int64: conn.ID, Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return bridge.Stored{}, false, nil
	}
	if err != nil {
		return bridge.Stored{}, false, fmt.Errorf("read the info of the connection %s: %w", conn.PublicID, err)
	}
	if r.Type != TypeBridge || r.Version != conn.Version {
		return bridge.Stored{}, false, nil
	}
	// Keep the observed pair even when the next read needs to repair it.
	cur := bridge.Stored{Info: bridge.Info{Raw: r.BridgeInfo}}
	if r.BridgeInfoReadAt.Valid {
		cur.ReadAt = r.BridgeInfoReadAt.Time.UTC()
		if i, err := bridge.DecodeInfo(r.BridgeInfo); err == nil {
			cur.Info = i
			return cur, true, nil
		}
	}
	return cur, false, nil
}

// StoreInfo replaces the observed info only if neither the Connection nor
// its copy changed during getInfo. Only a successful write sends a live hint.
func (s *Service) StoreInfo(ctx context.Context, conn bridge.Conn, observed, next bridge.Stored) (bool, error) {
	var saved bool
	err := s.cfg.Store.InTx(ctx, func(q Queries) error {
		n, err := q.SetBridgeInfo(ctx, dbgen.SetBridgeInfoParams{OrgID: s.cfg.OrgID, ID: conn.ID, Info: next.Info.Raw,
			ReadAt: next.ReadAt.UTC(), Version: conn.Version, PreviousInfo: observed.Info.Raw,
			PreviousReadAt: pgtype.Timestamptz{Time: observed.ReadAt.UTC(), Valid: !observed.ReadAt.IsZero()}})
		if err != nil {
			return fmt.Errorf("record the info of the connection %s: %w", conn.PublicID, err)
		}
		if n == 0 {
			return nil
		}
		saved = true
		return q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: Hint, ID: conn.PublicID})
	})
	return saved && err == nil, err
}

// PushConnection is the Bridge Connection publicID for the push callback (bridge.Connections) with its event delivery
// mode, and in push mode its client, kept until the Connection changes, whose settings hold the push secret. A
// Connection in poll mode has no client: its secrets are never opened, so that the callback refuses it as it refuses
// an unknown one, whether they can be opened or not. A Connection that is unknown, deleted or not a Bridge Connection
// is bridge.ErrNoConnection.
func (s *Service) PushConnection(ctx context.Context, publicID string) (bridge.Conn, string, error) {
	row, err := s.row(ctx, s.cfg.Store, publicID)
	if errors.Is(err, ErrNotFound) || (err == nil && row.Type != TypeBridge) {
		return bridge.Conn{}, "", bridge.ErrNoConnection
	}
	if err != nil {
		return bridge.Conn{}, "", err
	}
	conn, mode := bridge.Conn{ID: row.ID, PublicID: row.PublicID, Version: row.Version}, row.BridgeEventDelivery.String
	if mode != bridge.EventDeliveryPush {
		return conn, mode, nil
	}
	conn.Client, err = s.cachedBridgeClient(row.ID, row.Version, func() (*bridge.Client, error) {
		return s.bridgeClient(row)
	})
	if err != nil {
		return bridge.Conn{}, "", err
	}
	return conn, mode, nil
}

// BridgeConn is the Bridge Connection publicID with its client, kept until the Connection changes, for the calls of an
// Account link by code (bridge.LinkConnections); a Connection that is unknown, deleted or not a Bridge Connection is
// bridge.ErrNoConnection.
func (s *Service) BridgeConn(ctx context.Context, publicID string) (bridge.Conn, error) {
	row, err := s.row(ctx, s.cfg.Store, publicID)
	if errors.Is(err, ErrNotFound) || (err == nil && row.Type != TypeBridge) {
		return bridge.Conn{}, bridge.ErrNoConnection
	}
	if err != nil {
		return bridge.Conn{}, err
	}
	c, err := s.cachedBridgeClient(row.ID, row.Version, func() (*bridge.Client, error) { return s.bridgeClient(row) })
	if err != nil {
		return bridge.Conn{}, err
	}
	return bridge.Conn{ID: row.ID, PublicID: row.PublicID, Version: row.Version, Client: c}, nil
}

// PollingConnections lists the Bridge Connections in poll mode for the Leader's poller (bridge.Connections), each with
// its client, kept until the Connection changes, and its stored cursor. A Connection whose client cannot be built has
// the error instead of a client, and the poller logs it.
func (s *Service) PollingConnections(ctx context.Context) ([]bridge.Polled, error) {
	rows, err := s.cfg.Store.ListBridgePollingConnections(ctx, s.cfg.OrgID)
	if err != nil {
		return nil, fmt.Errorf("list the bridge connections to poll: %w", err)
	}
	out := make([]bridge.Polled, 0, len(rows))
	for _, r := range rows {
		row := dbgen.GetConnectionRow{ID: r.ID, PublicID: r.PublicID, Type: TypeBridge, BridgeBaseUrl: r.BridgeBaseUrl,
			BotTokenCiphertext: r.BotTokenCiphertext, BotTokenKeyID: r.BotTokenKeyID,
			BotTokenUpdatedAt: r.BotTokenUpdatedAt, Proxy: r.Proxy, ProxyPasswordCiphertext: r.ProxyPasswordCiphertext,
			ProxyPasswordKeyID: r.ProxyPasswordKeyID, ProxyPasswordUpdatedAt: r.ProxyPasswordUpdatedAt,
			Version: r.Version}
		p := bridge.Polled{Conn: bridge.Conn{ID: r.ID, PublicID: r.PublicID, Version: r.Version}}
		p.Conn.Client, p.Err = s.cachedBridgeClient(r.ID, r.Version, func() (*bridge.Client, error) {
			return s.bridgeClient(row)
		})
		if r.BridgeEventsCursor.Valid {
			p.Cursor = &r.BridgeEventsCursor.String
		}
		out = append(out, p)
	}
	return out, nil
}

// StoreEventsCursor stores the cursor of the events of the Bridge Connection c, or drops it when cursor is nil
// (bridge.Connections); it stores nothing once the Connection changed since c was read, or was deleted. It is not a
// change of the configuration.
func (s *Service) StoreEventsCursor(ctx context.Context, c bridge.Conn, cursor *string) error {
	arg := dbgen.StoreBridgeEventsCursorParams{OrgID: s.cfg.OrgID, ID: c.ID, Version: c.Version}
	if cursor != nil {
		arg.Cursor = pgtype.Text{String: *cursor, Valid: true}
	}
	if _, err := s.cfg.Store.StoreBridgeEventsCursor(ctx, arg); err != nil {
		return fmt.Errorf("store the events cursor of the connection %s: %w", c.PublicID, err)
	}
	return nil
}

// HandleEventOnce runs f for the event eventID of the Bridge Connection connectionID unless its id was recorded
// within bridge.event_dedup_window (bridge.Connections), in one transaction that holds the claim's advisory lock — of
// the class bridgeEventLockClass, keyed by the Connection and the event id — so that a second copy of the event waits
// for the first and then finds its id recorded; once f succeeded, the id is recorded at the business clock's now and
// the transaction commits. f runs its own transactions on other connections of the pool: the claim holds no row lock
// that the dispatcher takes. An error of f records nothing, so that the event comes again; a crash after f and before
// the commit repeats f once on redelivery, which the dispatcher's preconditions turn into a refusal or a no-op
// (ADR-0017).
func (s *Service) HandleEventOnce(ctx context.Context, connectionID int64, eventID string,
	f func(context.Context) error) (bool, error) {
	ran := false
	err := s.cfg.Store.InTx(ctx, func(q Queries) error {
		if err := q.LockBridgeEvent(ctx, dbgen.LockBridgeEventParams{LockClass: bridgeEventLockClass,
			ConnectionID: connectionID, EventID: eventID}); err != nil {
			return fmt.Errorf("lock the event: %w", err)
		}
		seen, err := q.BridgeEventSeen(ctx, dbgen.BridgeEventSeenParams{OrgID: s.cfg.OrgID,
			ConnectionID: connectionID, EventID: eventID})
		if err != nil {
			return fmt.Errorf("read the record of the event: %w", err)
		}
		if seen {
			return nil
		}
		if err := f(ctx); err != nil {
			return err
		}
		if err := q.RecordBridgeEvent(ctx, dbgen.RecordBridgeEventParams{OrgID: s.cfg.OrgID,
			ConnectionID: connectionID, EventID: eventID, SeenAt: s.cfg.Clocks.Business.Now()}); err != nil {
			return fmt.Errorf("record the event: %w", err)
		}
		ran = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return ran, nil
}

// PruneEventsSeen deletes at most limit records of Bridge event ids seen bridge.event_dedup_window before now, on the
// business clock, for short-lived pruning, and returns how many it deleted.
func (s *Service) PruneEventsSeen(ctx context.Context, now time.Time, limit int32) (int64, error) {
	n, err := s.cfg.Store.PruneBridgeEventsSeen(ctx, dbgen.PruneBridgeEventsSeenParams{OrgID: s.cfg.OrgID,
		Before: now.Add(-bridge.EventDedupWindow), BatchSize: limit})
	if err != nil {
		return 0, fmt.Errorf("prune the bridge events seen: %w", err)
	}
	return n, nil
}
