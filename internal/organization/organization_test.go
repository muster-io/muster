// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package organization

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/internalalerts"
	"github.com/muster-io/muster/internal/keyring"
	keyringdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/organization/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// fakeStore keeps the rows in memory; each err field fails its call.
type fakeStore struct {
	org                          *dbgen.CreateOrganizationParams
	policy                       *dbgen.CreateOutboundPolicyParams
	creates, policyCreates       int
	getErr, createErr, policyErr error
	getPolicyErr                 error
	mappingJSON, stylesJSON      []byte
}

func (s *fakeStore) GetOrganization(context.Context) (dbgen.GetOrganizationRow, error) {
	if s.getErr != nil {
		return dbgen.GetOrganizationRow{}, s.getErr
	}
	if s.org == nil {
		return dbgen.GetOrganizationRow{}, pgx.ErrNoRows
	}
	o := s.org
	row := dbgen.GetOrganizationRow{
		ID: 7, PublicID: o.PublicID, Name: o.Name, TimeZone: o.TimeZone, WorkdayStart: o.WorkdayStart,
		WeekStart: o.WeekStart, WorkingDays: o.WorkingDays, WorkdayEnd: o.WorkdayEnd, SeverityLabel: o.SeverityLabel,
		SeverityMapping: o.SeverityMapping, SeverityStyles: o.SeverityStyles,
		InstanceLabels: o.InstanceLabels, RetentionStoredSnapshotsDays: o.RetentionStoredSnapshotsDays,
		RetentionAlertDetailsDays: o.RetentionAlertDetailsDays, RetentionAuditLogDays: o.RetentionAuditLogDays,
		RetentionAlertGroupSummariesDays: o.RetentionAlertGroupSummariesDays, TotpRequired: o.TotpRequired,
		OidcTokenGraceSeconds: o.OidcTokenGraceSeconds, TeamLabel: o.TeamLabel,
	}
	if s.mappingJSON != nil {
		row.SeverityMapping = s.mappingJSON
	}
	if s.stylesJSON != nil {
		row.SeverityStyles = s.stylesJSON
	}
	return row, nil
}

func (s *fakeStore) CreateOrganization(_ context.Context, arg dbgen.CreateOrganizationParams) (int64, error) {
	if s.createErr != nil {
		return 0, s.createErr
	}
	s.creates++
	s.org = &arg
	return 7, nil
}

func (s *fakeStore) CreateOutboundPolicy(_ context.Context, arg dbgen.CreateOutboundPolicyParams) (int64, error) {
	if s.policyErr != nil {
		return 0, s.policyErr
	}
	if s.policy != nil {
		return 0, nil
	}
	s.policyCreates++
	s.policy = &arg
	return 1, nil
}

func (s *fakeStore) GetOutboundPolicy(_ context.Context, orgID int64) (dbgen.GetOutboundPolicyRow, error) {
	if s.getPolicyErr != nil {
		return dbgen.GetOutboundPolicyRow{}, s.getPolicyErr
	}
	if s.policy == nil || s.policy.OrgID != orgID {
		return dbgen.GetOutboundPolicyRow{}, pgx.ErrNoRows
	}
	return dbgen.GetOutboundPolicyRow{Policy: s.policy.Policy, Allowed: s.policy.Allowed, Denied: s.policy.Denied}, nil
}

var now = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

// TestEnsureCreatesTheDefaults: the values of defaults.md, as stored and as read back.
func TestEnsureCreatesTheDefaults(t *testing.T) {
	s := &fakeStore{}
	var log bytes.Buffer
	if err := Ensure(t.Context(), s, logging.New(&log, logging.LevelInfo), now); err != nil {
		t.Fatal(err)
	}
	o := s.org
	if _, err := publicid.Parse(publicid.Organization, o.PublicID); err != nil {
		t.Errorf("public id %q: %v", o.PublicID, err)
	}
	if o.Name != "Muster" || o.TimeZone != "UTC" || o.WorkdayStart != "09:00" || o.WeekStart != "monday" ||
		o.SeverityLabel != "severity" || !o.CriticalIsUrgent ||
		strings.Join(o.InstanceLabels, ",") != "pod,instance,container,endpoint" ||
		o.RetentionStoredSnapshotsDays != 14 || o.RetentionAlertDetailsDays != 90 ||
		o.RetentionAlertGroupSummariesDays != 730 || o.RetentionAuditLogDays != 365 || o.TotpRequired != "nobody" ||
		o.OidcTokenGraceSeconds != 604800 || !o.CreatedAt.Equal(now) {
		t.Errorf("organization %+v", o)
	}
	if string(o.SeverityMapping) != `[{"value":"critical","level":"critical"},{"value":"warning","level":"warning"},`+
		`{"value":"info","level":"info"},{"value":"none","level":"info"}]` {
		t.Errorf("severity mapping %s", o.SeverityMapping)
	}
	if string(o.SeverityStyles) != `[{"level":"critical","emoji":"🟥","color":"#d32f2f"},`+
		`{"level":"warning","emoji":"🟧","color":"#f57c00"},{"level":"info","emoji":"🟦","color":"#1976d2"}]` {
		t.Errorf("severity styles %s", o.SeverityStyles)
	}
	p := s.policy
	if p.OrgID != 7 || p.Policy != "standard" || p.Allowed == nil || len(p.Allowed) != 0 || p.Denied == nil ||
		len(p.Denied) != 0 || !p.UpdatedAt.Equal(now) {
		t.Errorf("outbound policy %+v", p)
	}
	var line map[string]any
	if err := json.Unmarshal(log.Bytes(), &line); err != nil || line["event"] != "organization_created" ||
		line["organization"] != o.PublicID {
		t.Errorf("log %s", log.String())
	}

	got, err := Current(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.ID, want.PublicID = 7, o.PublicID
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Current = %+v\nwant %+v", got, want)
	}
}

func TestEnsureChangesNothingThatExists(t *testing.T) {
	s := &fakeStore{}
	log := logging.New(&bytes.Buffer{}, logging.LevelInfo)
	if err := Ensure(t.Context(), s, log, now); err != nil {
		t.Fatal(err)
	}
	id := s.org.PublicID
	var out bytes.Buffer
	if err := Ensure(t.Context(), s, logging.New(&out, logging.LevelInfo), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s.creates != 1 || s.policyCreates != 1 || s.org.PublicID != id || !s.policy.UpdatedAt.Equal(now) {
		t.Errorf("a second start changed the rows: creates %d, policies %d", s.creates, s.policyCreates)
	}
	if out.Len() != 0 {
		t.Errorf("a second start logged %s", out.String())
	}

	// An Organization whose policy is missing, as after an interrupted first start, gains it.
	s.policy = nil
	if err := Ensure(t.Context(), s, log, now); err != nil || s.policy == nil || s.creates != 1 {
		t.Errorf("Ensure = %v, policy %v, creates %d", err, s.policy, s.creates)
	}
}

func TestEnsureErrors(t *testing.T) {
	boom := errors.New("boom")
	log := logging.New(&bytes.Buffer{}, logging.LevelInfo)
	for want, s := range map[string]*fakeStore{
		"read the organization: boom":              {getErr: boom},
		"create the organization: boom":            {createErr: boom},
		"create the outbound address policy: boom": {policyErr: boom},
	} {
		if err := Ensure(t.Context(), s, log, now); err == nil || err.Error() != want {
			t.Errorf("Ensure = %v, want %q", err, want)
		}
	}
}

func TestCurrentErrors(t *testing.T) {
	boom := errors.New("boom")
	log := logging.New(&bytes.Buffer{}, logging.LevelInfo)
	created := func(f func(*fakeStore)) *fakeStore {
		s := &fakeStore{}
		if err := Ensure(t.Context(), s, log, now); err != nil {
			t.Fatal(err)
		}
		f(s)
		return s
	}
	for want, s := range map[string]*fakeStore{
		"read the organization: boom":            {getErr: boom},
		"read the outbound address policy: boom": created(func(s *fakeStore) { s.getPolicyErr = boom }),
		"read the severity mapping":              created(func(s *fakeStore) { s.mappingJSON = []byte("{") }),
		"read the severity styles":               created(func(s *fakeStore) { s.stylesJSON = []byte("{") }),
	} {
		if _, err := Current(t.Context(), s); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("Current = %v, want %q", err, want)
		}
	}
	if NewStore(nil) == nil {
		t.Error("NewStore returned nil")
	}
}

// fakeSettings is the organization resource and the outbound address policy in memory; fail makes the named method
// fail.
type fakeSettings struct {
	hasOverrides bool
	row          dbgen.GetSettingsRow
	secrets      dbgen.GetOutgoingHeartbeatSecretsRow
	updates      []dbgen.UpdateSettingsParams
	audit        []auditdb.InsertAuditEntryParams
	hints        []db.Hint
	policy       dbgen.GetOutboundPolicySettingsRow
	policyUps    []dbgen.UpdateOutboundPolicyParams
	notified     []int64
	values       []dbgen.ListSeverityValuesRow
	valueArgs    []dbgen.ListSeverityValuesParams
	// buttonUpdates are the open_group_updates rows organization_buttons, and woken the notifications on their channel.
	buttonUpdates []dbgen.InsertOrganizationUpdateParams
	woken         []string
	// gateways are the Bridge Connections a call of the Notification rules may name.
	gateways []dbgen.ListRuleGatewaysRow
	fail     map[string]error
}

func newFakeSettings(t *testing.T) *fakeSettings {
	t.Helper()
	d := Defaults()
	mapping, _ := json.Marshal(d.SeverityMapping)
	styles, _ := json.Marshal(d.SeverityStyles)
	return &fakeSettings{row: dbgen.GetSettingsRow{
		ID: 7, PublicID: "RGAAAAAAAAAAAA", Name: d.Name, TimeZone: d.TimeZone, WorkdayStart: d.WorkdayStart,
		WeekStart: d.WeekStart, WorkingDays: d.WorkingDays, WorkdayEnd: d.WorkdayEnd, SeverityLabel: d.SeverityLabel,
		SeverityMapping: mapping, SeverityStyles: styles, InstanceLabels: d.InstanceLabels,
		RetentionStoredSnapshotsDays: 14, RetentionAlertDetailsDays: 90, RetentionAlertGroupSummariesDays: 730,
		RetentionAuditLogDays: 365, TotpRequired: "nobody", OidcTokenGraceSeconds: 7 * 24 * 3600,
		OutgoingHeartbeatProxy: []byte(`{"enabled": false}`), Version: 1, TeamLabel: "team",
		NotificationRules: notificationrules.Defaults().JSON(), DirectMessages: true,
	}, policy: dbgen.GetOutboundPolicySettingsRow{Policy: "standard", Allowed: []string{"127.0.0.0/8"},
		Denied: []string{}, Version: 1}, fail: map[string]error{}}
}

func (s *fakeSettings) InTx(_ context.Context, f func(SettingsQueries) error) error {
	if err := s.fail["InTx"]; err != nil {
		return err
	}
	before := *s
	err := f(s)
	if err != nil {
		*s = before
	}
	return err
}

func (*fakeSettings) DB() dbgen.DBTX { return nil }

func (s *fakeSettings) GetSettings(_ context.Context, orgID int64) (dbgen.GetSettingsRow, error) {
	if err := s.fail["GetSettings"]; err != nil || orgID != 7 {
		return dbgen.GetSettingsRow{}, errors.Join(err, pgx.ErrNoRows)
	}
	return s.row, nil
}

func (s *fakeSettings) LockDefaultProfile(_ context.Context, arg dbgen.LockDefaultProfileParams) (int64, error) {
	if arg.OrgID != 7 || arg.PublicID != "MP0000000000AB" {
		return 0, pgx.ErrNoRows
	}
	return 42, s.fail["LockDefaultProfile"]
}
func (s *fakeSettings) HasPresentationOverrides(_ context.Context, orgID int64) (bool, error) {
	if orgID != 7 {
		return false, pgx.ErrNoRows
	}
	return s.hasOverrides, s.fail["HasPresentationOverrides"]
}

func (s *fakeSettings) LockSettings(context.Context, int64) (int64, error) {
	return s.row.Version, s.fail["LockSettings"]
}

func (s *fakeSettings) GetOutgoingHeartbeatSecrets(context.Context, int64) (dbgen.GetOutgoingHeartbeatSecretsRow,
	error) {
	return s.secrets, s.fail["GetOutgoingHeartbeatSecrets"]
}

func (s *fakeSettings) UpdateSettings(_ context.Context, arg dbgen.UpdateSettingsParams) (int64, error) {
	if err := s.fail["UpdateSettings"]; err != nil {
		return 0, err
	}
	s.updates = append(s.updates, arg)
	s.row.Name, s.row.TimeZone, s.row.SeverityLabel = arg.Name, arg.TimeZone, arg.SeverityLabel
	s.row.WorkdayStart, s.row.WeekStart = arg.WorkdayStart, arg.WeekStart
	s.row.WorkingDays, s.row.WorkdayEnd = arg.WorkingDays, arg.WorkdayEnd
	s.row.SeverityMapping, s.row.SeverityStyles = arg.SeverityMapping, arg.SeverityStyles
	if arg.DefaultMessageProfileID.Valid && arg.DefaultMessageProfileID.Int64 == 42 {
		s.row.DefaultProfile = "MP0000000000AB"
	}
	if arg.MessageLabelExclusions != nil {
		s.row.MessageLabelExclusions = arg.MessageLabelExclusions
	}
	if arg.MessageStatusStyles != nil {
		s.row.MessageStatusStyles = arg.MessageStatusStyles
	}
	s.row.InstanceLabels = arg.InstanceLabels
	s.row.RetentionStoredSnapshotsDays = arg.RetentionStoredSnapshotsDays
	s.row.RetentionAlertDetailsDays = arg.RetentionAlertDetailsDays
	s.row.RetentionAlertGroupSummariesDays = arg.RetentionAlertGroupSummariesDays
	s.row.RetentionAuditLogDays = arg.RetentionAuditLogDays
	s.row.OidcTokenGraceSeconds = arg.OidcTokenGraceSeconds
	s.row.TotpRequired, s.row.Version = arg.TotpRequired, s.row.Version+1
	s.row.OutgoingHeartbeatProxy, s.row.Buttons, s.row.TeamLabel = arg.Proxy, arg.Buttons, arg.TeamLabel.String
	s.row.NotificationRules, s.row.ManagedBy = arg.NotificationRules, arg.ManagedBy
	s.row.DirectMessages = arg.DirectMessages
	s.row.OutgoingHeartbeatUrlSet, s.row.OutgoingHeartbeatUrlUpdatedAt = arg.UrlCiphertext != nil, arg.UrlUpdatedAt
	s.row.OutgoingHeartbeatProxyPasswordSet = arg.ProxyPasswordCiphertext != nil
	s.row.OutgoingHeartbeatProxyPasswordUpdatedAt = arg.ProxyPasswordUpdatedAt
	s.secrets = dbgen.GetOutgoingHeartbeatSecretsRow{
		OutgoingHeartbeatUrlCiphertext: arg.UrlCiphertext, OutgoingHeartbeatUrlKeyID: arg.UrlKeyID,
		OutgoingHeartbeatUrlUpdatedAt:            arg.UrlUpdatedAt,
		OutgoingHeartbeatProxyPasswordCiphertext: arg.ProxyPasswordCiphertext,
		OutgoingHeartbeatProxyPasswordKeyID:      arg.ProxyPasswordKeyID,
		OutgoingHeartbeatProxyPasswordUpdatedAt:  arg.ProxyPasswordUpdatedAt,
	}
	return 1, nil
}

func (s *fakeSettings) ListRuleGateways(_ context.Context, orgID int64) ([]dbgen.ListRuleGatewaysRow, error) {
	if err := s.fail["ListRuleGateways"]; err != nil || orgID != 7 {
		return nil, errors.Join(err, errors.New("another organization"))
	}
	return s.gateways, nil
}

func (s *fakeSettings) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	if err := s.fail["InsertAuditEntry"]; err != nil {
		return err
	}
	s.audit = append(s.audit, arg)
	return nil
}

func (s *fakeSettings) Notify(_ context.Context, h db.Hint) error {
	if err := s.fail["Notify"]; err != nil {
		return err
	}
	s.hints = append(s.hints, h)
	return nil
}

func (s *fakeSettings) GetOutboundPolicySettings(_ context.Context, orgID int64) (dbgen.GetOutboundPolicySettingsRow,
	error) {
	if err := s.fail["GetOutboundPolicySettings"]; err != nil || orgID != 7 {
		return dbgen.GetOutboundPolicySettingsRow{}, errors.Join(err, pgx.ErrNoRows)
	}
	return s.policy, nil
}

func (s *fakeSettings) LockOutboundPolicy(context.Context, int64) (int64, error) {
	return s.policy.Version, s.fail["LockOutboundPolicy"]
}

func (s *fakeSettings) UpdateOutboundPolicy(_ context.Context, arg dbgen.UpdateOutboundPolicyParams) (int64, error) {
	if err := s.fail["UpdateOutboundPolicy"]; err != nil {
		return 0, err
	}
	s.policyUps = append(s.policyUps, arg)
	s.policy = dbgen.GetOutboundPolicySettingsRow{Policy: arg.Policy, Allowed: arg.Allowed, Denied: arg.Denied,
		Version: s.policy.Version + 1, ManagedBy: arg.ManagedBy}
	return 1, nil
}

func (s *fakeSettings) ListSeverityValues(_ context.Context, arg dbgen.ListSeverityValuesParams) (
	[]dbgen.ListSeverityValuesRow, error) {
	s.valueArgs = append(s.valueArgs, arg)
	return s.values, s.fail["ListSeverityValues"]
}

func (s *fakeSettings) InsertOrganizationUpdate(_ context.Context,
	arg dbgen.InsertOrganizationUpdateParams) error {
	if err := s.fail["InsertOrganizationUpdate"]; err != nil {
		return err
	}
	s.buttonUpdates = append(s.buttonUpdates, arg)
	return nil
}

func (s *fakeSettings) NotifyOpenGroupUpdates(_ context.Context, channel string) error {
	if err := s.fail["NotifyOpenGroupUpdates"]; err != nil {
		return err
	}
	s.woken = append(s.woken, channel)
	return nil
}

func (s *fakeSettings) NotifyOutboundPolicy(_ context.Context, orgID int64) error {
	if err := s.fail["NotifyOutboundPolicy"]; err != nil {
		return err
	}
	s.notified = append(s.notified, orgID)
	return nil
}

// inputOf is the update that changes nothing of o.
func inputOf(o Organization) Input {
	return Input{
		Name: o.Name, TimeZone: o.TimeZone, SeverityLabel: o.SeverityLabel, SeverityMapping: o.SeverityMapping,
		SeverityStyles: o.SeverityStyles, CriticalIsUrgent: o.CriticalIsUrgent, InstanceLabels: o.InstanceLabels,
		Retention: o.Retention, TOTPRequired: o.TOTPRequired,
		OIDCTokenGraceSeconds: int64(o.OIDCTokenGrace / time.Second),
		HeartbeatProxy:        ProxyInput{Enabled: o.OutgoingHeartbeat.Proxy.Enabled},
	}
}

var (
	actor = audit.User(1, "SRAAAAAAAAAAAA")
	t0    = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
)

// TestTOTPPolicyCovers is C-03.FR-10: local_users covers accounts with a password, everyone covers all.
func TestTOTPPolicyCovers(t *testing.T) {
	for _, c := range []struct {
		p           TOTPPolicy
		local, want bool
	}{
		{TOTPNobody, true, false}, {TOTPLocalUsers, true, true}, {TOTPLocalUsers, false, false},
		{TOTPEveryone, false, true}, {TOTPEveryone, true, true},
	} {
		if got := c.p.Covers(c.local); got != c.want {
			t.Errorf("%s covers local=%v: %v", c.p, c.local, got)
		}
	}
}

// TestOrganizationGet: the resource with its Secrets only as set or not.
func TestOrganizationGet(t *testing.T) {
	s := newFakeSettings(t)
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	s.row.OutgoingHeartbeatUrlSet = true
	s.row.OutgoingHeartbeatUrlUpdatedAt = pgtype.Timestamptz{Time: at, Valid: true}
	s.row.OutgoingHeartbeatProxy = []byte(`{"enabled": true, "type": "http", "address": "proxy:3128", "username": "u"}`)
	o, err := NewService(7, s, nil, nil).Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	hb := o.OutgoingHeartbeat
	if o.PublicID != "RGAAAAAAAAAAAA" || o.WorkdayStart != "09:00" || o.WeekStart != "monday" ||
		o.TOTPRequired != TOTPNobody || o.OIDCTokenGrace != 7*24*time.Hour ||
		!hb.URL.Set || !hb.URL.UpdatedAt.Equal(at) || hb.ProxyPassword.Set || hb.ProxyPassword.UpdatedAt != nil ||
		!hb.Proxy.Enabled || hb.Proxy.Type != "http" || *hb.Proxy.Username != "u" || len(o.SeverityMapping) != 4 ||
		o.Version != 1 {
		t.Errorf("Get = %+v", o)
	}
	for field, bad := range map[string]func(*fakeSettings){
		"mapping": func(s *fakeSettings) { s.row.SeverityMapping = []byte("{") },
		"styles":  func(s *fakeSettings) { s.row.SeverityStyles = []byte("{") },
		"proxy":   func(s *fakeSettings) { s.row.OutgoingHeartbeatProxy = []byte("[") },
		"query":   func(s *fakeSettings) { s.fail["GetSettings"] = errors.New("db down") },
	} {
		s := newFakeSettings(t)
		bad(s)
		if _, err := NewService(7, s, nil, nil).Get(t.Context()); err == nil {
			t.Errorf("%s: no error", field)
		}
	}
}

// TestOrganizationUpdate is C-20.FR-1, FR-8 and C-04.FR-8: an Admin changes each setting of the Organization with
// If-Match; the change is written, moves the version, is recorded as organization.updated with the diff at the
// field's pointer, announced with one organization hint and logged as organization_updated. A stale version is
// ErrVersionMismatch and changes nothing; an update that changes nothing writes nothing.
func TestOrganizationUpdate(t *testing.T) {
	s := newFakeSettings(t)
	var log bytes.Buffer
	logger := logging.New(&log, logging.LevelInfo)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0)).WithLog(logger)
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	in.TOTPRequired = TOTPEveryone
	stale := int64(9)
	if _, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, &stale, in); !errors.Is(err,
		ErrVersionMismatch) || len(s.updates) != 0 {
		t.Errorf("a stale version: %v", err)
	}
	v := int64(1)
	got, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, &v, in)
	if err != nil || got.TOTPRequired != TOTPEveryone || got.Version != 2 {
		t.Fatalf("Update = %+v, %v", got, err)
	}
	if len(s.audit) != 1 || s.audit[0].Action != ActionUpdated || s.audit[0].ResourceType.String != ResourceType ||
		string(s.audit[0].Diff) != `[{"pointer":"/totp_required","before":"nobody","after":"everyone"}]` {
		t.Errorf("audit = %+v", s.audit)
	}
	if len(s.hints) != 1 || s.hints[0] != (db.Hint{OrgID: 7, Type: HintOrganization}) {
		t.Errorf("hints = %+v", s.hints)
	}
	if !strings.Contains(log.String(), `"event":"organization_updated"`) ||
		!strings.Contains(log.String(), `"fields":"/totp_required"`) {
		t.Errorf("log %s", log.String())
	}
	log.Reset()
	if got, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in); err != nil ||
		got.Version != 2 || len(s.audit) != 1 || len(s.hints) != 1 || log.Len() != 0 {
		t.Errorf("an update without a change = %+v, %v, %d entries, log %s", got, err, len(s.audit), log.String())
	}
	changes := []struct {
		pointer string
		change  func(*Input)
		check   func(Organization) bool
	}{
		{"/name", func(in *Input) { in.Name = " Ops " }, func(o Organization) bool { return o.Name == "Ops" }},
		{"/time_zone", func(in *Input) { in.TimeZone = "Europe/Berlin" },
			func(o Organization) bool { return o.TimeZone == "Europe/Berlin" }},
		{"/workday_start", func(in *Input) { in.WorkdayStart = new("17:59") },
			func(o Organization) bool { return o.WorkdayStart == "17:59" }},
		{"/working_days", func(in *Input) { in.WorkingDays = new([]string{"sunday", "monday"}) },
			func(o Organization) bool { return slices.Equal(o.WorkingDays, []string{"monday", "sunday"}) }},
		{"/workday_end", func(in *Input) { in.WorkdayEnd = new("23:59") },
			func(o Organization) bool { return o.WorkdayEnd == "23:59" }},
		{"/week_start", func(in *Input) { in.WeekStart = new("saturday") },
			func(o Organization) bool { return o.WeekStart == "saturday" }},
		{"/severity_label", func(in *Input) { in.SeverityLabel = "level" },
			func(o Organization) bool { return o.SeverityLabel == "level" }},
		{"/severity_mapping", func(in *Input) {
			in.SeverityMapping = append(slices.Clone(in.SeverityMapping), SeverityMapping{"P1", SeverityCritical})
		}, func(o Organization) bool { return len(o.SeverityMapping) == 5 && o.SeverityMapping[4].Value == "P1" }},
		{"/severity_styles", func(in *Input) {
			in.SeverityStyles = slices.Clone(in.SeverityStyles)
			in.SeverityStyles[1].Color = "#000000"
		}, func(o Organization) bool { return o.SeverityStyles[1].Color == "#000000" }},
		{"/instance_labels", func(in *Input) { in.InstanceLabels = []string{"node"} },
			func(o Organization) bool { return slices.Equal(o.InstanceLabels, []string{"node"}) }},
		{"/retention/stored_snapshots_days", func(in *Input) { in.Retention.StoredSnapshotsDays = 1 },
			func(o Organization) bool { return o.Retention.StoredSnapshotsDays == 1 }},
		{"/retention/alert_details_days", func(in *Input) { in.Retention.AlertDetailsDays = 30 },
			func(o Organization) bool { return o.Retention.AlertDetailsDays == 30 }},
		{"/retention/alert_group_summaries_days", func(in *Input) { in.Retention.AlertGroupSummariesDays = 400 },
			func(o Organization) bool { return o.Retention.AlertGroupSummariesDays == 400 }},
		{"/retention/audit_log_days", func(in *Input) { in.Retention.AuditLogDays = 36500 },
			func(o Organization) bool { return o.Retention.AuditLogDays == 36500 }},
		{"/oidc_token_grace_seconds", func(in *Input) { in.OIDCTokenGraceSeconds = 3600 },
			func(o Organization) bool { return o.OIDCTokenGrace == time.Hour }},
		{"/totp_required", func(in *Input) { in.TOTPRequired = TOTPLocalUsers },
			func(o Organization) bool { return o.TOTPRequired == TOTPLocalUsers }},
	}
	for _, c := range changes {
		entries, hints, version := len(s.audit), len(s.hints), got.Version
		in := inputOf(got)
		c.change(&in)
		got, err = svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, &version, in)
		if err != nil || !c.check(got) || got.Version != version+1 {
			t.Fatalf("%s: %+v, %v", c.pointer, got, err)
		}
		var diff []audit.Change
		if err := json.Unmarshal(s.audit[len(s.audit)-1].Diff, &diff); err != nil || len(s.audit) != entries+1 ||
			len(diff) != 1 || diff[0].Pointer != c.pointer || len(s.hints) != hints+1 {
			t.Errorf("%s: diff %s, %d entries, %d hints", c.pointer, s.audit[len(s.audit)-1].Diff, len(s.audit),
				len(s.hints))
		}
		// The change is stored: a new read shows it.
		if read, err := svc.Get(t.Context()); err != nil || !c.check(read) {
			t.Errorf("%s: read back %+v, %v", c.pointer, read, err)
		}
	}
	// "critical is Urgent" is always on from 0.2.0: an update that turns it off, or leaves it out, changes nothing and
	// is never in a diff (C-26.FR-10).
	for _, off := range []bool{false, true} {
		entries, version := len(s.audit), got.Version
		in = inputOf(got)
		in.CriticalIsUrgent = off
		if got, err = svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, &version, in); err != nil ||
			!got.CriticalIsUrgent || got.Version != version || len(s.audit) != entries {
			t.Errorf("critical is Urgent %v: %+v, %v, %d entries", off, got, err, len(s.audit)-entries)
		}
		if read, err := svc.Get(t.Context()); err != nil || !read.CriticalIsUrgent {
			t.Errorf("critical is Urgent %v: read back %+v, %v", off, read, err)
		}
	}
	// Clearing Secrets that are not set and keeping the omitted ones change nothing.
	in = inputOf(got)
	in.HeartbeatURL = SecretInput{Given: true, Null: true}
	in.HeartbeatProxy.Password = SecretInput{Given: true, Null: true}
	in.HeartbeatProxy.UsernameSet = true
	if _, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in); err != nil {
		t.Errorf("clearing unset Secrets: %v", err)
	}
	for _, method := range []string{"InTx", "LockSettings", "GetSettings", "GetOutgoingHeartbeatSecrets",
		"UpdateSettings", "InsertAuditEntry", "Notify"} {
		s := newFakeSettings(t)
		s.fail[method] = errors.New("db down")
		svc := NewService(7, s, audit.NewWriter(logging.New(&log, logging.LevelInfo), clock.NewManual(t0)),
			clock.NewManual(t0))
		in := inputOf(Organization{Name: "Muster", TimeZone: "UTC", SeverityLabel: "severity",
			SeverityMapping: Defaults().SeverityMapping, SeverityStyles: Defaults().SeverityStyles,
			CriticalIsUrgent: true, InstanceLabels: Defaults().InstanceLabels,
			Retention: Retention{14, 90, 730, 365}, OIDCTokenGrace: 7 * 24 * time.Hour})
		in.TOTPRequired = TOTPEveryone
		if _, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in); err == nil {
			t.Errorf("%s: no error", method)
		}
	}
}

// TestOrganizationUpdateValidation: each field that is not valid is refused at its full JSON pointer with its code,
// and nothing is written, recorded or announced.
func TestOrganizationUpdateValidation(t *testing.T) {
	long := strings.Repeat("x", 201)
	for _, c := range []struct {
		pointer, code string
		change        func(*Input)
	}{
		{"/name", CodeTooShort, func(in *Input) { in.Name = "  " }},
		{"/name", CodeTooLong, func(in *Input) { in.Name = long }},
		{"/name", CodeInvalidFormat, func(in *Input) { in.Name = "a\nb" }},
		{"/time_zone", CodeInvalidFormat, func(in *Input) { in.TimeZone = "Mars/Olympus" }},
		{"/time_zone", CodeInvalidFormat, func(in *Input) { in.TimeZone = "Local" }},
		{"/workday_start", CodeInvalidFormat, func(in *Input) { in.WorkdayStart = new("24:00") }},
		{"/workday_start", CodeInvalidFormat, func(in *Input) { in.WorkdayStart = new("9:00") }},
		// C-25.FR-9, P-63: the working day ends later than it starts; the field the update changes is refused.
		{"/workday_start", CodeOutOfRange, func(in *Input) { in.WorkdayStart = new("18:00") }},
		{"/workday_end", CodeOutOfRange, func(in *Input) { in.WorkdayEnd = new("09:00") }},
		{"/workday_end", CodeOutOfRange, func(in *Input) {
			in.WorkdayStart, in.WorkdayEnd = new("20:00"), new("19:00")
		}},
		{"/workday_end", CodeInvalidFormat, func(in *Input) { in.WorkdayEnd = new("18:0") }},
		{"/working_days", CodeRequired, func(in *Input) { in.WorkingDays = new([]string{}) }},
		{"/working_days/1", CodeInvalidFormat, func(in *Input) { in.WorkingDays = new([]string{"monday", "weekend"}) }},
		{"/working_days/1", CodeDuplicate, func(in *Input) { in.WorkingDays = new([]string{"monday", "monday"}) }},
		{"/workday_start", CodeInvalidFormat, func(in *Input) { in.WorkdayStart = new("09:60") }},
		{"/workday_start", CodeInvalidFormat, func(in *Input) { in.WorkdayStart = new("") }},
		{"/week_start", CodeInvalidFormat, func(in *Input) { in.WeekStart = new("weekend") }},
		{"/week_start", CodeInvalidFormat, func(in *Input) { in.WeekStart = new("Monday") }},
		{"/severity_label", CodeInvalidFormat, func(in *Input) { in.SeverityLabel = "2severity" }},
		{"/severity_mapping/4/value", CodeTooShort, func(in *Input) {
			in.SeverityMapping = append(in.SeverityMapping, SeverityMapping{"", SeverityInfo})
		}},
		{"/severity_mapping/4/value", CodeDuplicate, func(in *Input) {
			in.SeverityMapping = append(in.SeverityMapping, SeverityMapping{"warning", SeverityCritical})
		}},
		{"/severity_mapping/4/level", CodeInvalidFormat, func(in *Input) {
			in.SeverityMapping = append(in.SeverityMapping, SeverityMapping{"P1", "urgent"})
		}},
		{"/severity_styles/2/level", CodeInvalidFormat, func(in *Input) { in.SeverityStyles[2].Level = "debug" }},
		{"/severity_styles/2/level", CodeDuplicate, func(in *Input) { in.SeverityStyles[2].Level = SeverityWarning }},
		{"/severity_styles/1/emoji", CodeTooShort, func(in *Input) { in.SeverityStyles[1].Emoji = " " }},
		{"/severity_styles/1/emoji", CodeTooLong, func(in *Input) { in.SeverityStyles[1].Emoji = long }},
		{"/severity_styles/1/color", CodeInvalidFormat, func(in *Input) { in.SeverityStyles[1].Color = "red" }},
		{"/severity_styles", CodeRequired, func(in *Input) { in.SeverityStyles = in.SeverityStyles[:2] }},
		{"/instance_labels/1", CodeInvalidFormat, func(in *Input) { in.InstanceLabels = []string{"pod", "a-b"} }},
		{"/instance_labels/1", CodeDuplicate, func(in *Input) { in.InstanceLabels = []string{"pod", "pod"} }},
		{"/retention/stored_snapshots_days", CodeOutOfRange, func(in *Input) { in.Retention.StoredSnapshotsDays = 0 }},
		{"/retention/alert_details_days", CodeOutOfRange, func(in *Input) { in.Retention.AlertDetailsDays = -1 }},
		{"/retention/alert_group_summaries_days", CodeOutOfRange,
			func(in *Input) { in.Retention.AlertGroupSummariesDays = MaxRetentionDays + 1 }},
		{"/retention/audit_log_days", CodeOutOfRange, func(in *Input) { in.Retention.AuditLogDays = 9999999 }},
		{"/totp_required", CodeInvalidFormat, func(in *Input) { in.TOTPRequired = "sometimes" }},
		{"/oidc_token_grace_seconds", CodeOutOfRange, func(in *Input) { in.OIDCTokenGraceSeconds = 0 }},
		{"/oidc_token_grace_seconds", CodeOutOfRange,
			func(in *Input) { in.OIDCTokenGraceSeconds = MaxOIDCTokenGraceSeconds + 1 }},
	} {
		s := newFakeSettings(t)
		svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo),
			clock.NewManual(t0)), clock.NewManual(t0))
		o, _ := svc.Get(t.Context())
		in := inputOf(o)
		in.SeverityMapping, in.SeverityStyles = slices.Clone(in.SeverityMapping), slices.Clone(in.SeverityStyles)
		c.change(&in)
		_, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != c.pointer || f.Code != c.code ||
			f.Detail == "" {
			t.Errorf("%s %s: %v", c.pointer, c.code, err)
		}
		if len(s.updates) != 0 || len(s.audit) != 0 || len(s.hints) != 0 {
			t.Errorf("%s: a refused update was written", c.pointer)
		}
	}
	// The limits themselves are accepted, and an empty mapping counts every value as warning.
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	in.Name, in.SeverityMapping, in.InstanceLabels = strings.Repeat("я", 200), nil, nil
	in.Retention = Retention{MaxRetentionDays, 1, 1, 1}
	in.OIDCTokenGraceSeconds = MaxOIDCTokenGraceSeconds
	got, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in)
	if err != nil || got.SeverityMapping == nil || len(got.SeverityMapping) != 0 || got.InstanceLabels == nil ||
		string(s.updates[0].SeverityMapping) != "[]" {
		t.Errorf("the limits: %+v, %v", got, err)
	}
}

// TestRetentionOrder is C-20.AC-6: summaries kept shorter than details are refused with retention_order at
// /retention/alert_group_summaries_days and change nothing; equal periods are accepted.
func TestRetentionOrder(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	in.Retention.AlertGroupSummariesDays, in.Retention.AlertDetailsDays = 30, 90
	_, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in)
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/retention/alert_group_summaries_days" ||
		f.Code != CodeRetentionOrder || !strings.Contains(f.Detail, "(90 days)") {
		t.Errorf("summaries below details: %v", err)
	}
	if len(s.updates) != 0 || s.row.RetentionAlertGroupSummariesDays != 730 {
		t.Error("a refused order changed the row")
	}
	in.Retention.AlertGroupSummariesDays = 90
	got, err := svc.Update(t.Context(), actor, audit.TransportUI, netip.Addr{}, nil, in)
	if err != nil || got.Retention.AlertGroupSummariesDays != 90 || got.Retention.AlertDetailsDays != 90 {
		t.Fatalf("equal periods: %+v, %v", got.Retention, err)
	}
	if string(s.audit[0].Diff) != `[{"pointer":"/retention/alert_group_summaries_days","before":730,"after":90}]` {
		t.Errorf("diff %s", s.audit[0].Diff)
	}
}

// TestSnoozePresetSettings is C-20.FR-9 and C-20.AC-7 on the service: the read carries the start of the working day
// and the first day of the week; 24:00, 9:00 and weekend are refused with invalid_format at the field and change
// nothing; 08:30 with sunday is stored, recorded as organization.updated with both fields in its diff and announced;
// an update that omits both keeps them, also when it changes another field.
func TestSnoozePresetSettings(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, err := svc.Get(t.Context())
	if err != nil || o.WorkdayStart != "09:00" || o.WeekStart != "monday" {
		t.Fatalf("Get = %+v, %v", o, err)
	}
	for _, c := range []struct {
		pointer string
		change  func(*Input)
	}{
		{"/workday_start", func(in *Input) { in.WorkdayStart = new("24:00") }},
		{"/workday_start", func(in *Input) { in.WorkdayStart = new("9:00") }},
		{"/week_start", func(in *Input) { in.WeekStart = new("weekend") }},
	} {
		in := inputOf(o)
		in.WorkdayStart, in.WeekStart = new("08:30"), new("sunday")
		c.change(&in)
		_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != c.pointer || f.Code != CodeInvalidFormat {
			t.Errorf("%s: %v", c.pointer, err)
		}
		if len(s.updates) != 0 || len(s.audit) != 0 || len(s.hints) != 0 || s.row.WorkdayStart != "09:00" ||
			s.row.WeekStart != "monday" {
			t.Errorf("%s: a refused update changed the organization", c.pointer)
		}
	}

	in := inputOf(o)
	in.WorkdayStart, in.WeekStart = new("08:30"), new("sunday")
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil || got.WorkdayStart != "08:30" || got.WeekStart != "sunday" || len(s.updates) != 1 ||
		s.updates[0].WorkdayStart != "08:30" || s.updates[0].WeekStart != "sunday" {
		t.Fatalf("08:30 with sunday = %+v, %v", got, err)
	}
	if len(s.audit) != 1 || s.audit[0].Action != ActionUpdated || string(s.audit[0].Diff) !=
		`[{"pointer":"/workday_start","before":"09:00","after":"08:30"},`+
			`{"pointer":"/week_start","before":"monday","after":"sunday"}]` {
		t.Errorf("audit = %+v", s.audit)
	}
	if len(s.hints) != 1 || s.hints[0] != (db.Hint{OrgID: 7, Type: HintOrganization}) {
		t.Errorf("hints = %+v", s.hints)
	}

	in = inputOf(got)
	if in.WorkdayStart != nil || in.WeekStart != nil {
		t.Fatalf("inputOf sets the settings: %+v", in)
	}
	if kept, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		kept.WorkdayStart != "08:30" || kept.WeekStart != "sunday" || len(s.updates) != 1 || len(s.audit) != 1 {
		t.Errorf("an update that omits both = %+v, %v, %d writes", kept, err, len(s.updates))
	}
	in.Name = "Ops"
	kept, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil || kept.WorkdayStart != "08:30" || kept.WeekStart != "sunday" || len(s.updates) != 2 ||
		s.updates[1].WorkdayStart != "08:30" || s.updates[1].WeekStart != "sunday" ||
		string(s.audit[1].Diff) != `[{"pointer":"/name","before":"Muster","after":"Ops"}]` {
		t.Errorf("another change that omits both = %+v, %v, diff %s", kept, err, s.audit[len(s.audit)-1].Diff)
	}
	if read, err := svc.Get(t.Context()); err != nil || read.WorkdayStart != "08:30" || read.WeekStart != "sunday" {
		t.Errorf("read back %+v, %v", read, err)
	}
}

// TestButtonSet is C-28.FR-8 and FR-10 on the service: the Organization reads every button until an update lists its
// items, which is stored, recorded as organization.updated with /buttons in its diff, announced, and requests the
// re-render of the Root messages that follow it — one open_group_updates row organization_buttons at the business
// time of the change and a notification on muster_open_group_updates; an update that omits the set keeps it and
// requests nothing, as does one that sends the same set again; all true ignores the items; the refusals are 422 at the
// item's pointer and change nothing; a failed request rolls the change back; a stored set that is not one fails the
// read.
func TestButtonSet(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, err := svc.Get(t.Context())
	if err != nil || !o.Buttons.All || o.Buttons.Items != nil {
		t.Fatalf("Get = %+v, %v", o.Buttons, err)
	}
	day := int64(86400)
	tomorrow := buttons.PresetTomorrow
	in := inputOf(o)
	in.Buttons = &ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemAcknowledge},
		{Button: buttons.ItemSnooze, SnoozeSeconds: &day}, {Button: buttons.ItemSnoozePreset, Preset: &tomorrow}}}
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	want := []buttons.Item{{Button: buttons.ItemAcknowledge}, {Button: buttons.ItemSnooze, SnoozeSeconds: 86400},
		{Button: buttons.ItemSnoozePreset, Preset: buttons.PresetTomorrow}}
	if err != nil || got.Buttons.All || !slices.Equal(got.Buttons.Items, want) {
		t.Fatalf("an own list = %+v, %v", got.Buttons, err)
	}
	stored := `{"all":false,"items":[{"button":"acknowledge"},{"button":"snooze","snooze_seconds":86400},` +
		`{"button":"snooze_preset","preset":"tomorrow"}]}`
	if len(s.updates) != 1 || string(s.updates[0].Buttons) != stored {
		t.Errorf("stored %s", s.updates[0].Buttons)
	}
	if len(s.audit) != 1 || string(s.audit[0].Diff) != `[{"pointer":"/buttons","before":{"all":true},"after":`+
		stored+`}]` {
		t.Errorf("diff %s", s.audit[0].Diff)
	}
	if len(s.hints) != 1 || s.hints[0] != (db.Hint{OrgID: 7, Type: HintOrganization}) {
		t.Errorf("hints = %+v", s.hints)
	}
	if len(s.buttonUpdates) != 1 || s.buttonUpdates[0] != (dbgen.InsertOrganizationUpdateParams{OrgID: 7,
		Kind: "organization_buttons", RequestedAt: t0}) || !slices.Equal(s.woken, []string{OpenGroupUpdatesChannel}) {
		t.Errorf("re-render requested %+v, woken %v", s.buttonUpdates, s.woken)
	}
	if read, err := svc.Get(t.Context()); err != nil || !slices.Equal(read.Buttons.Items, want) {
		t.Errorf("read back %+v, %v", read.Buttons, err)
	}

	in = inputOf(got)
	in.Name = "Ops"
	if kept, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		!slices.Equal(kept.Buttons.Items, want) || string(s.updates[1].Buttons) != stored ||
		len(s.buttonUpdates) != 1 || string(s.audit[1].Diff) != `[{"pointer":"/name","before":"Muster","after":"Ops"}]` {
		t.Errorf("an update that omits the set = %+v, %v", kept.Buttons, err)
	}
	in.Buttons = &ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemAcknowledge},
		{Button: buttons.ItemSnooze, SnoozeSeconds: &day}, {Button: buttons.ItemSnoozePreset, Preset: &tomorrow}}}
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		len(s.updates) != 2 || len(s.buttonUpdates) != 1 {
		t.Errorf("the same set again: %v, %d writes", err, len(s.updates))
	}
	in.Buttons = &ButtonSetInput{All: true, Items: []buttons.ItemInput{{Button: buttons.ItemResolve}}}
	if all, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		!all.Buttons.All || all.Buttons.Items != nil || string(s.updates[2].Buttons) != `{"all":true}` ||
		len(s.buttonUpdates) != 2 {
		t.Errorf("all again = %+v, %v", all.Buttons, err)
	}

	zero := int64(0)
	for _, c := range []struct {
		pointer, code string
		set           ButtonSetInput
	}{
		{"/buttons/items", CodeRequired, ButtonSetInput{}},
		{"/buttons/items/1", CodeDuplicate, ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemResolve},
			{Button: buttons.ItemResolve}}}},
		{"/buttons/items/0", CodeRequired, ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemSnooze}}}},
		{"/buttons/items/0", CodeOutOfRange, ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemSnooze,
			SnoozeSeconds: &zero}}}},
		{"/buttons/items/1", CodeRequired, ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemResolve},
			{Button: buttons.ItemSnoozePreset}}}},
	} {
		writes := len(s.updates)
		in.Buttons = &c.set
		_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != c.pointer || f.Code != c.code ||
			f.Detail == "" {
			t.Errorf("%s %s: %v", c.pointer, c.code, err)
		}
		if len(s.updates) != writes || len(s.buttonUpdates) != 2 {
			t.Errorf("%s %s: a refused set was written", c.pointer, c.code)
		}
	}

	for _, method := range []string{"InsertOrganizationUpdate", "NotifyOpenGroupUpdates"} {
		s.fail = map[string]error{method: errors.New("no")}
		in.Buttons = &ButtonSetInput{Items: []buttons.ItemInput{{Button: buttons.ItemResolve}}}
		if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err == nil ||
			!strings.Contains(err.Error(), "no") {
			t.Errorf("%s fails: %v", method, err)
		}
		if read, _ := svc.Get(t.Context()); !read.Buttons.All {
			t.Errorf("%s fails: the change was kept", method)
		}
	}
	s.fail = map[string]error{}
	s.row.Buttons = []byte(`[]`)
	if _, err := svc.Get(t.Context()); err == nil {
		t.Error("a stored set that is an array was read")
	}
}

// TestValidTimeZone: the rule the Organization and User profiles share.
func TestValidTimeZone(t *testing.T) {
	for name, want := range map[string]bool{
		"UTC": true, "Europe/Berlin": true, "America/Argentina/Buenos_Aires": true, "": false, "Local": false,
		"Mars/Olympus": false, "../../etc/passwd": false, strings.Repeat("A", 65): false,
	} {
		if got := ValidTimeZone(name); got != want {
			t.Errorf("ValidTimeZone(%q) = %v", name, got)
		}
	}
}

// TestSeverityValues is C-20.AC-4 on the service: the values of the current severity label within the 14 days of the
// business clock, each with its count and the level of the current mapping; an unmapped value is warning, not mapped.
func TestSeverityValues(t *testing.T) {
	s := newFakeSettings(t)
	s.values = []dbgen.ListSeverityValuesRow{{Value: "P5", Alerts: 2}, {Value: "critical", Alerts: 1}}
	svc := NewService(7, s, nil, clock.NewManual(t0))
	got, err := svc.SeverityValues(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := SeverityValues{WindowDays: 14, Items: []SeverityValue{
		{Value: "P5", Count: 2, Level: SeverityWarning}, {Value: "critical", Count: 1, Level: SeverityCritical,
			Mapped: true},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SeverityValues = %+v", got)
	}
	if a := s.valueArgs[0]; a.OrgID != 7 || a.Label != "severity" || !a.Since.Equal(t0.Add(-14*24*time.Hour)) ||
		a.MaxValues != maxSeverityValues {
		t.Errorf("query %+v", a)
	}
	s.values = nil
	if got, err := svc.SeverityValues(t.Context()); err != nil || got.Items == nil || len(got.Items) != 0 {
		t.Errorf("no values = %+v, %v", got, err)
	}
	s.fail["ListSeverityValues"] = errors.New("db down")
	if _, err := svc.SeverityValues(t.Context()); err == nil {
		t.Error("a failed query: no error")
	}
	s.fail["GetSettings"] = errors.New("db down")
	if _, err := svc.SeverityValues(t.Context()); err == nil {
		t.Error("a failed read: no error")
	}
}

type keyState struct {
	keyring.Store
	row *keyringdb.GetKeyringStateRow
}

func (s *keyState) GetKeyringState(context.Context) (keyringdb.GetKeyringStateRow, error) {
	if s.row == nil {
		return keyringdb.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *s.row, nil
}

func (s *keyState) CreateKeyringState(_ context.Context, p keyringdb.CreateKeyringStateParams) (int64, error) {
	s.row = &keyringdb.GetKeyringStateRow{ActiveKeyID: p.ActiveKeyID, CanaryKeyID: p.ActiveKeyID,
		CanaryCiphertext: p.CanaryCiphertext}
	return 1, nil
}

// activeKeyring is a Keyring of one key, active.
func activeKeyring(t *testing.T) *keyring.Keyring {
	t.Helper()
	k, err := keyring.New([][]byte{bytes.Repeat([]byte{'o'}, keyring.KeySize)}, false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := k.Establish(t.Context(), &keyState{}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Open(t.Context(), logging.New(&bytes.Buffer{}, logging.LevelInfo), st); err != nil {
		t.Fatal(err)
	}
	return k
}

func heartbeatService(t *testing.T) (*Service, *fakeSettings, *keyring.Keyring) {
	t.Helper()
	s := newFakeSettings(t)
	k := activeKeyring(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0)).WithKeyring(k)
	return svc, s, k
}

const hookURL = "https://hc.example.org/ping/0f6c2a1e-secret-token?k=v"

// TestUpdateHeartbeatURLEncrypted covers C-19.FR-7 on the setting: the URL is stored encrypted for its field, read
// back only as set, and the Audit log diff says only that it changed; an equal value again still changes it.
func TestUpdateHeartbeatURLEncrypted(t *testing.T) {
	svc, s, k := heartbeatService(t)
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	in.HeartbeatURL = keyring.Replace(hookURL)
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if !got.OutgoingHeartbeat.URL.Set || !got.OutgoingHeartbeat.URL.UpdatedAt.Equal(t0) || got.Version != 2 {
		t.Errorf("Update = %+v", got.OutgoingHeartbeat)
	}
	u := s.updates[0]
	if !u.UrlChanged || bytes.Contains(u.UrlCiphertext, []byte("secret-token")) || !u.UrlKeyID.Valid {
		t.Errorf("update %+v", u)
	}
	plain, err := k.OpenSecret(FieldHeartbeatURL, secretOf(u.UrlCiphertext, u.UrlKeyID, u.UrlUpdatedAt))
	if err != nil || string(plain) != hookURL {
		t.Errorf("OpenSecret = %v", err)
	}
	if _, err := k.OpenSecret(FieldHeartbeatProxyPassword, secretOf(u.UrlCiphertext, u.UrlKeyID,
		u.UrlUpdatedAt)); err == nil {
		t.Error("the ciphertext opens for another field")
	}
	if len(s.audit) != 1 || string(s.audit[0].Diff) != `[{"pointer":"/outgoing_heartbeat/url","secret_changed":true}]` {
		t.Errorf("audit %s", s.audit[0].Diff)
	}
	if !slices.Equal(s.hints, []db.Hint{{OrgID: 7, Type: HintOrganization}, {OrgID: 7, Type: HintSystemStatus}}) {
		t.Errorf("hints %v", s.hints)
	}
	in = inputOf(got)
	in.HeartbeatURL = keyring.Replace(hookURL)
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		len(s.audit) != 2 {
		t.Errorf("the same value again: %v, %d entries", err, len(s.audit))
	}
}

// TestUpdateHeartbeatURLClearResetsResult: clearing the URL clears it and its last result, is recorded and sends the
// system-status hint; a change that keeps the URL sends none.
func TestUpdateHeartbeatURLClearResetsResult(t *testing.T) {
	svc, s, _ := heartbeatService(t)
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	in.HeartbeatURL = keyring.Replace(hookURL)
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil {
		t.Fatal(err)
	}
	in.HeartbeatURL = keyring.Clear
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil || got.OutgoingHeartbeat.URL.Set {
		t.Fatalf("Update = %+v, %v", got.OutgoingHeartbeat, err)
	}
	if u := s.updates[1]; !u.UrlChanged || u.UrlCiphertext != nil || u.UrlKeyID.Valid || !u.UrlUpdatedAt.Valid {
		t.Errorf("update %+v", u)
	}
	if got := s.hints[len(s.hints)-2:]; !slices.Equal(got, []db.Hint{{OrgID: 7, Type: HintOrganization},
		{OrgID: 7, Type: HintSystemStatus}}) {
		t.Errorf("hints of the clear %v", got)
	}
	// The TOTP policy alone keeps the URL and its result.
	hints := len(s.hints)
	in.TOTPRequired = TOTPEveryone
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil {
		t.Fatal(err)
	}
	if u := s.updates[2]; u.UrlChanged {
		t.Errorf("a TOTP change reset the result: %+v", u)
	}
	if got := s.hints[hints:]; !slices.Equal(got, []db.Hint{{OrgID: 7, Type: HintOrganization}}) {
		t.Errorf("hints of a TOTP change %v", got)
	}
}

// TestUpdateHeartbeatProxy: the proxy of the outgoing heartbeat is the shared proxy object, its password a Secret; an
// invalid field names its pointer.
func TestUpdateHeartbeatProxy(t *testing.T) {
	svc, s, k := heartbeatService(t)
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	typ, addr, user := "http", "proxy.example.org:3128", "hb"
	in.HeartbeatProxy = ProxyInput{Enabled: true, Type: &typ, Address: &addr, UsernameSet: true, Username: &user,
		Password: keyring.Replace("proxy-pw")}
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	p := got.OutgoingHeartbeat.Proxy
	if !p.Enabled || p.Type != "http" || p.Address != addr || *p.Username != "hb" || !got.OutgoingHeartbeat.ProxyPassword.Set {
		t.Errorf("proxy %+v", got.OutgoingHeartbeat)
	}
	u := s.updates[0]
	if pw, err := k.OpenSecret(FieldHeartbeatProxyPassword, secretOf(u.ProxyPasswordCiphertext,
		u.ProxyPasswordKeyID, u.ProxyPasswordUpdatedAt)); err != nil || pw != "proxy-pw" || u.UrlChanged {
		t.Errorf("password %v, update %+v", err, u)
	}
	diff := string(s.audit[0].Diff)
	for _, want := range []string{`"pointer":"/outgoing_heartbeat/proxy/enabled"`,
		`"pointer":"/outgoing_heartbeat/proxy/address","before":"","after":"proxy.example.org:3128"`,
		`{"pointer":"/outgoing_heartbeat/proxy/password","secret_changed":true}`} {
		if !strings.Contains(diff, want) {
			t.Errorf("diff %s lacks %s", diff, want)
		}
	}
	if strings.Contains(diff, "proxy-pw") {
		t.Errorf("the diff has the password: %s", diff)
	}
	bad := "nohost"
	in = inputOf(got)
	in.HeartbeatProxy = ProxyInput{Enabled: true, Address: &bad}
	_, err = svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/outgoing_heartbeat/proxy/address" ||
		f.Code != "invalid_format" || !strings.Contains(f.Error(), f.Pointer) {
		t.Errorf("a bad address: %v", err)
	}
	in.HeartbeatProxy = ProxyInput{Enabled: true, Password: keyring.Replace("")}
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err == nil {
		t.Error("an empty password was accepted")
	} else if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/outgoing_heartbeat/proxy/password" ||
		f.Code != "too_short" {
		t.Errorf("an empty password: %v", err)
	}
}

// TestUpdateHeartbeatURLInvalid: a URL that is not an absolute http or https URL with a host, has a fragment or is
// too long is refused at its pointer, without the URL in the error; an empty one is too short.
func TestUpdateHeartbeatURLInvalid(t *testing.T) {
	svc, s, _ := heartbeatService(t)
	o, _ := svc.Get(t.Context())
	for _, raw := range []string{"ftp://hc.example.org/x", "/relative", "https://", "https://hc.example.org/#frag",
		"https://hc.example.org/" + strings.Repeat("a", maxHeartbeatURL), " https://hc.example.org/", "http://:80/"} {
		in := inputOf(o)
		in.HeartbeatURL = keyring.Replace(logging.Secret(raw))
		_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/outgoing_heartbeat/url" ||
			f.Code != "invalid_format" || strings.Contains(f.Detail, "hc.example.org") {
			t.Errorf("%q: %v", raw, err)
		}
	}
	in := inputOf(o)
	in.HeartbeatURL = keyring.Replace("")
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err == nil {
		t.Error("an empty URL was accepted")
	} else if f, ok := errors.AsType[*FieldError](err); !ok || f.Code != "too_short" {
		t.Errorf("an empty URL: %v", err)
	}
	if len(s.updates) != 0 {
		t.Errorf("a refused update wrote %d", len(s.updates))
	}
}

// TestUpdateWithoutKeyring: a Service without a Keyring refuses to set a Secret instead of panicking, still refuses an
// empty one as too short, and still clears one.
func TestUpdateWithoutKeyring(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, _ := svc.Get(t.Context())
	in := inputOf(o)
	in.HeartbeatURL = keyring.Replace(hookURL)
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); !errors.Is(err,
		errNoKeyring) {
		t.Errorf("Update = %v", err)
	}
	in.HeartbeatURL = keyring.Replace("")
	_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/outgoing_heartbeat/url" ||
		f.Code != "too_short" {
		t.Errorf("an empty URL without a keyring: %v", err)
	}
	in.HeartbeatURL = keyring.Clear
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil {
		t.Errorf("clearing: %v", err)
	}
}

// TestTeamLabel is C-25.FR-5 and C-20.FR-1 revised for L2: the Organization reads the Team label team; an update
// changes it, writes it and records it in the diff of organization.updated; an update that omits it keeps it; a label
// that an Internal alert sets itself — alertname, severity, the entity and name labels of the registry and those of
// the Internal alerts of L2, schedule and team_id among them — is refused with reserved_label at /team_label, and one
// that is not a label name with invalid_format, changing nothing.
func TestTeamLabel(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, err := svc.Get(t.Context())
	if err != nil || o.TeamLabel != "team" {
		t.Fatalf("Get = %q, %v", o.TeamLabel, err)
	}
	for _, label := range []string{"alertname", "severity", "integration", "integration_name", "route_name",
		"destination", "destination_name", "template", "schedule", "schedule_name", "team_id", "team_name",
		"connection", "connection_name"} {
		in := inputOf(o)
		in.TeamLabel = new(label)
		_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/team_label" || f.Code != CodeReservedLabel {
			t.Errorf("%s: %v", label, err)
		}
	}
	for _, label := range []string{"", "team-name", "1team"} {
		in := inputOf(o)
		in.TeamLabel = new(label)
		_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/team_label" || f.Code != CodeInvalidFormat {
			t.Errorf("%q: %v", label, err)
		}
	}
	if len(s.updates) != 0 || len(s.audit) != 0 || s.row.TeamLabel != "team" {
		t.Fatal("a refused update changed the organization")
	}
	in := inputOf(o)
	in.TeamLabel = new("owner_team")
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil || got.TeamLabel != "owner_team" || len(s.updates) != 1 || s.updates[0].TeamLabel.String != "owner_team" {
		t.Fatalf("owner_team = %q, %v", got.TeamLabel, err)
	}
	if len(s.audit) != 1 || s.audit[0].Action != ActionUpdated || string(s.audit[0].Diff) !=
		`[{"pointer":"/team_label","before":"team","after":"owner_team"}]` {
		t.Errorf("audit = %+v", s.audit)
	}
	// C-25.FR-13: the new Team label requests the evaluation of the Teams of the open Alert Groups, without a Team, and
	// C-29.FR-2 the re-render of the open Root messages, whose default "Labels in the message" add it.
	if !slices.Equal(s.buttonUpdates, []dbgen.InsertOrganizationUpdateParams{{OrgID: 7, Kind: KindTeamEvaluation,
		RequestedAt: t0}, {OrgID: 7, Kind: KindMessageSettings, RequestedAt: t0}}) ||
		!slices.Equal(s.woken, []string{OpenGroupUpdatesChannel, OpenGroupUpdatesChannel}) {
		t.Errorf("evaluation requested %+v, woken %v", s.buttonUpdates, s.woken)
	}
	in = inputOf(got)
	in.Name = "Ops"
	if kept, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		kept.TeamLabel != "owner_team" || s.updates[1].TeamLabel.String != "owner_team" || len(s.buttonUpdates) != 2 {
		t.Errorf("an update that omits it = %q, %v, rows %+v", kept.TeamLabel, err, s.buttonUpdates)
	}
	for _, method := range []string{"InsertOrganizationUpdate", "NotifyOpenGroupUpdates"} {
		s.fail = map[string]error{method: errors.New("no")}
		in = inputOf(got)
		in.TeamLabel = new("service_team")
		if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err == nil ||
			!strings.Contains(err.Error(), "evaluate the teams of the open alert groups") {
			t.Errorf("%s fails: %v", method, err)
		}
	}
	s.fail = map[string]error{}
	reserved := internalalerts.ReservedLabels()
	if !slices.IsSorted(reserved) || !slices.Contains(reserved, "team_id") || slices.Contains(reserved, "team") {
		t.Errorf("reserved labels %v", reserved)
	}
}

// TestMessageSettingsRows is C-29.FR-1 to FR-3 on the update of the Organization: a changed Severity label, Instance
// labels, time zone, start of the working day or first day of the week writes in the update's transaction one
// open_group_updates row organization_message_settings without a scope, requested at the business time of the update,
// and wakes the workers; the order of the Instance labels counts. A save of the same values, or of a setting the Root
// messages do not show, writes none, and a failing row or notification fails the update.
func TestMessageSettingsRows(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, err := svc.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	row := dbgen.InsertOrganizationUpdateParams{OrgID: 7, Kind: KindMessageSettings, RequestedAt: t0}
	for _, c := range []struct {
		name   string
		change func(in *Input)
		rows   int
	}{
		{"the same values", func(*Input) {}, 0},
		{"a name", func(in *Input) { in.Name = "Ops" }, 0},
		{"a severity label", func(in *Input) { in.SeverityLabel = "priority" }, 1},
		{"instance labels", func(in *Input) { in.InstanceLabels = []string{"pod", "instance"} }, 1},
		{"instance labels in another order", func(in *Input) { in.InstanceLabels = []string{"instance", "pod"} }, 1},
		{"a time zone", func(in *Input) { in.TimeZone = "Europe/Berlin" }, 1},
		{"the same time zone again", func(*Input) {}, 0},
		{"a start of the working day", func(in *Input) { in.WorkdayStart = new("08:30") }, 1},
		{"the same start of the working day", func(in *Input) { in.WorkdayStart = new("08:30") }, 0},
		{"a first day of the week", func(in *Input) { in.WeekStart = new("sunday") }, 1},
		{"an end of the working day", func(in *Input) { in.WorkdayEnd = new("17:00") }, 0},
	} {
		cur, err := svc.Get(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		in := inputOf(cur)
		c.change(&in)
		s.buttonUpdates, s.woken = nil, nil
		if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(s.buttonUpdates) != c.rows || len(s.woken) != c.rows ||
			(c.rows == 1 && s.buttonUpdates[0] != row) {
			t.Errorf("%s: rows %+v, woken %v", c.name, s.buttonUpdates, s.woken)
		}
	}
	for _, method := range []string{"InsertOrganizationUpdate", "NotifyOpenGroupUpdates"} {
		s.fail = map[string]error{method: errors.New("no")}
		in := inputOf(o)
		in.TimeZone = "Asia/Tokyo"
		if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err == nil ||
			!strings.Contains(err.Error(), "re-render the open root messages for the organization's settings") {
			t.Errorf("%s fails: %v", method, err)
		}
	}
	s.fail = map[string]error{}
}

// markDiff is the diff of the Audit log entry a.
func markDiff(t *testing.T, a auditdb.InsertAuditEntryParams) []audit.Change {
	t.Helper()
	var d []audit.Change
	if err := json.Unmarshal(a.Diff, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestManagedBy is C-33.FR-11 on the Organization's settings and the Outbound address policy, which exist once: each
// reads null until a write sets the mark; a write with it sets it, one without keeps it, null clears it, and a value
// outside the format is refused at /managed_by and writes nothing; the Audit log diff carries each change. A save of
// the mark alone of the settings requests no re-render and one of the policy sends no NOTIFY, runs no hook and logs no
// outbound_policy_updated; a change of the time zone of a marked Organization still re-renders the open Root messages.
func TestManagedBy(t *testing.T) {
	s := newFakeSettings(t)
	var log bytes.Buffer
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0)).WithLog(logging.New(&log, logging.LevelInfo))
	hooks := 0
	svc.WithOutboundPolicyChanged(func() { hooks++ })
	ctx := t.Context()
	o, err := svc.Get(ctx)
	if err != nil || o.ManagedBy != nil {
		t.Fatalf("the settings start marked: %v, %v", o.ManagedBy, err)
	}
	for _, v := range []string{"Terraform", strings.Repeat("a", 33), ""} {
		in := inputOf(o)
		in.Name, in.ManagedBy = "Renamed", managedby.Set(v)
		_, err := svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, in)
		if fe, ok := errors.AsType[*FieldError](err); !ok || fe.Pointer != "/managed_by" || fe.Code != CodeInvalidFormat {
			t.Errorf("settings with %q = %v", v, err)
		}
	}
	if len(s.updates) != 0 || len(s.audit) != 0 {
		t.Fatal("a refused mark wrote the settings")
	}
	in := inputOf(o)
	in.ManagedBy = managedby.Set("terraform")
	got, err := svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil || got.ManagedBy == nil || *got.ManagedBy != "terraform" || got.Version != 2 ||
		s.updates[0].ManagedBy.String != "terraform" || len(s.buttonUpdates) != 0 || len(s.woken) != 0 {
		t.Fatalf("mark the settings = %v, %v, %d re-renders", got.ManagedBy, err, len(s.buttonUpdates))
	}
	if d := markDiff(t, s.audit[0]); len(d) != 1 || d[0].Pointer != "/managed_by" || d[0].After != "terraform" ||
		d[0].Before != nil || !strings.Contains(log.String(), `"fields":"/managed_by"`) {
		t.Errorf("the Audit log of the mark: %s, log %s", s.audit[0].Diff, log.String())
	}
	if again, _ := svc.Get(ctx); again.ManagedBy == nil || *again.ManagedBy != "terraform" {
		t.Errorf("read after the mark = %v", again.ManagedBy)
	}
	in = inputOf(got)
	in.TimeZone = "Europe/Berlin"
	got, err = svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil || got.ManagedBy == nil || *got.ManagedBy != "terraform" || len(s.buttonUpdates) != 1 ||
		s.buttonUpdates[0].Kind != KindMessageSettings {
		t.Errorf("a new time zone of a marked Organization = %v, %v, rows %+v", got.ManagedBy, err, s.buttonUpdates)
	}
	if d := markDiff(t, s.audit[1]); len(d) != 1 || d[0].Pointer != "/time_zone" {
		t.Errorf("an update without the mark recorded %s", s.audit[1].Diff)
	}
	in = inputOf(got)
	in.ManagedBy = managedby.Clear
	if got, err = svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil || got.ManagedBy != nil {
		t.Errorf("clear the settings = %v, %v", got.ManagedBy, err)
	}
	if d := markDiff(t, s.audit[2]); len(d) != 1 || d[0].Before != "terraform" || d[0].After != nil {
		t.Errorf("the Audit log of clearing: %s", s.audit[2].Diff)
	}
	// The mark and a new time zone in one save, as a tool's first apply sends them (C-33.FR-14): the re-render is
	// requested as without the mark.
	in = inputOf(got)
	in.TimeZone, in.ManagedBy = "Asia/Tokyo", managedby.Set("opentofu")
	if got, err = svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		got.ManagedBy == nil || *got.ManagedBy != "opentofu" || len(s.buttonUpdates) != 2 ||
		s.buttonUpdates[1].Kind != KindMessageSettings {
		t.Errorf("the mark and a new time zone = %v, %v, rows %+v", got.ManagedBy, err, s.buttonUpdates)
	}
	if d := markDiff(t, s.audit[3]); len(d) != 2 || d[0].Pointer != "/time_zone" || d[1].Pointer != "/managed_by" {
		t.Errorf("the Audit log of the mark and a new time zone: %s", s.audit[3].Diff)
	}

	// The Outbound address policy.
	p, err := svc.OutboundPolicy(ctx)
	if err != nil || p.ManagedBy != nil {
		t.Fatalf("the policy starts marked: %v, %v", p.ManagedBy, err)
	}
	policy := OutboundPolicyInput{Mode: p.Mode, Allowed: p.Allowed, Denied: p.Denied}
	bad := policy
	bad.ManagedBy = managedby.Set("Terraform")
	if _, err := svc.UpdateOutboundPolicy(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, bad); !errors.As(err,
		new(*FieldError)) || len(s.policyUps) != 0 {
		t.Errorf("policy with Terraform = %v", err)
	}
	log.Reset()
	entries, hints := len(s.audit), len(s.hints)
	mark := policy
	mark.ManagedBy = managedby.Set("terraform")
	p, err = svc.UpdateOutboundPolicy(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, mark)
	if err != nil || p.ManagedBy == nil || *p.ManagedBy != "terraform" || p.Version != 2 || len(s.policyUps) != 1 {
		t.Fatalf("mark the policy = %v, %v", p.ManagedBy, err)
	}
	if len(s.notified) != 0 || hooks != 0 || strings.Contains(log.String(), "outbound_policy_updated") ||
		len(s.hints) != hints+1 || len(s.audit) != entries+1 {
		t.Errorf("a mark alone: notified %v, hooks %d, log %s", s.notified, hooks, log.String())
	}
	if d := markDiff(t, s.audit[entries]); len(d) != 1 || d[0].Pointer != "/managed_by" || d[0].After != "terraform" ||
		s.audit[entries].Action != ActionOutboundPolicyUpdated {
		t.Errorf("the Audit log of the policy's mark: %s", s.audit[entries].Diff)
	}
	strict := policy
	strict.Mode = OutboundStrict
	if p, err := svc.UpdateOutboundPolicy(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, strict); err != nil ||
		p.ManagedBy == nil || *p.ManagedBy != "terraform" || len(s.notified) != 1 || hooks != 1 {
		t.Errorf("a change of the marked policy = %v, %v, notified %v", p.ManagedBy, err, s.notified)
	}
	strict.ManagedBy = managedby.Clear
	if p, err := svc.UpdateOutboundPolicy(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, strict); err != nil ||
		p.ManagedBy != nil {
		t.Errorf("clear the policy = %v, %v", p.ManagedBy, err)
	}
	if d := markDiff(t, s.audit[len(s.audit)-1]); len(d) != 1 || d[0].Before != "terraform" || d[0].After != nil {
		t.Errorf("the Audit log of clearing the policy: %s", s.audit[len(s.audit)-1].Diff)
	}
	// The mark and a new policy in one save, as a tool's first apply sends them (C-33.FR-14): every replica applies the
	// new policy as without the mark.
	log.Reset()
	notified, ran := len(s.notified), hooks
	mixed := policy
	mixed.ManagedBy = managedby.Set("opentofu")
	if p, err := svc.UpdateOutboundPolicy(ctx, actor, audit.TransportAPI, netip.Addr{}, nil, mixed); err != nil ||
		p.Mode != OutboundStandard || p.ManagedBy == nil || *p.ManagedBy != "opentofu" {
		t.Fatalf("the mark and a new policy = %+v, %v", p, err)
	}
	if len(s.notified) != notified+1 || hooks != ran+1 || !strings.Contains(log.String(), `"event":"outbound_policy_updated"`) {
		t.Errorf("the mark and a new policy: notified %v, hooks %d, log %s", s.notified, hooks-ran, log.String())
	}
	if d := markDiff(t, s.audit[len(s.audit)-1]); len(d) != 2 || d[0].Pointer != "/policy" ||
		d[0].Before != string(OutboundStrict) || d[1].Pointer != "/managed_by" || d[1].After != "opentofu" {
		t.Errorf("the Audit log of the mark and a new policy: %s", s.audit[len(s.audit)-1].Diff)
	}
}

// ruleInput is an action of a request body.
func ruleInput(kind string, gateway *string, wait int) notificationrules.ActionInput {
	in := notificationrules.ActionInput{Kind: kind, GatewayID: gateway}
	if wait != 0 {
		in.WaitSeconds = &wait
	}
	return in
}

// TestNotificationRules is C-31.FR-2 and C-20.FR-1 revised for L2: the Organization reads the default Notification
// rules — normal a Mention, important a Mention, a wait of 5 minutes and a Mention — and updateOrganization changes
// them under the validation of a User's rules, recorded rule by rule in the diff of organization.updated; an update
// that omits them keeps them; a call needs only an existing Notification gateway, never a contact; a call whose
// gateway was deleted reads unavailable and stays when the rules are saved again; a rule beyond the limits is refused
// at its pointer under /notification_rules.
func TestNotificationRules(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, err := svc.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := string(o.NotificationRules.JSON()); got != `{"normal":[{"kind":"mention"}],"important":[{"kind":`+
		`"mention"},{"kind":"wait","wait_seconds":300},{"kind":"mention"}]}` {
		t.Errorf("the defaults = %s", got)
	}
	if len(o.NotificationRuleViews.Important) != 3 || !o.NotificationRuleViews.Important[1].Available {
		t.Errorf("the views = %+v", o.NotificationRuleViews)
	}

	gw := "cn0000000000g1" // normalized to upper case
	s.gateways = []dbgen.ListRuleGatewaysRow{{ID: 11, PublicID: "CN0000000000G1", Name: "Example Gateway", Live: true}}
	in := inputOf(o)
	in.NotificationRules = &notificationrules.SetInput{
		Normal: &[]notificationrules.ActionInput{ruleInput("mention", nil, 0)},
		Important: &[]notificationrules.ActionInput{ruleInput("call", &gw, 0), ruleInput("mention", nil, 0),
			ruleInput("wait", nil, 600), ruleInput("mention", nil, 0)},
	}
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	stored := `{"normal":[{"kind":"mention"}],"important":[{"kind":"call","gateway_id":"CN0000000000G1"},{"kind":` +
		`"mention"},{"kind":"wait","wait_seconds":600},{"kind":"mention"}]}`
	if string(got.NotificationRules.JSON()) != stored || len(s.updates) != 1 ||
		string(s.updates[0].NotificationRules) != stored {
		t.Errorf("stored %s", got.NotificationRules.JSON())
	}
	if v := got.NotificationRuleViews.Important[0]; !v.Available || v.Gateway == nil ||
		v.Gateway.Name != "Example Gateway" {
		t.Errorf("the call reads %+v", v)
	}
	if len(s.audit) != 1 || string(s.audit[0].Diff) != `[{"pointer":"/notification_rules/important","before":[`+
		`{"kind":"mention"},{"kind":"wait","wait_seconds":300},{"kind":"mention"}],"after":[{"kind":"call",`+
		`"gateway_id":"CN0000000000G1"},{"kind":"mention"},{"kind":"wait","wait_seconds":600},{"kind":"mention"}]}]` {
		t.Errorf("diff %s", s.audit[0].Diff)
	}

	// Omitted, the rules stay; the gateway deleted, the call reads unavailable and stays when saved again.
	in = inputOf(got)
	in.Name = "Ops"
	if kept, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil ||
		string(kept.NotificationRules.JSON()) != stored {
		t.Errorf("an update without them = %s, %v", kept.NotificationRules.JSON(), err)
	}
	s.gateways[0].Live = false
	read, err := svc.Get(t.Context())
	if err != nil || read.NotificationRuleViews.Important[0].Available ||
		read.NotificationRuleViews.Important[0].Reason != notificationrules.ReasonGatewayDeleted {
		t.Errorf("a deleted gateway reads %+v, %v", read.NotificationRuleViews.Important, err)
	}
	in = inputOf(read)
	in.NotificationRules = &notificationrules.SetInput{
		Normal:    &[]notificationrules.ActionInput{ruleInput("mention", nil, 0)},
		Important: &[]notificationrules.ActionInput{ruleInput("call", &gw, 0), ruleInput("mention", nil, 0)},
	}
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err != nil {
		t.Errorf("saved again with the deleted gateway: %v", err)
	}
	// Only as many calls as the stored rules have pass through the deleted gateway: the first takes the stored one,
	// the second is checked.
	s.gateways = append(s.gateways, dbgen.ListRuleGatewaysRow{ID: 12, PublicID: "CN0000000000G2", Name: "B",
		Live: true})
	in.NotificationRules.Normal = &[]notificationrules.ActionInput{ruleInput("call", &gw, 0)}
	_, err = svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
	if fe, ok := errors.AsType[*FieldError](err); !ok || fe.Pointer != "/notification_rules/important/0/gateway_id" ||
		fe.Code != "unknown_id" {
		t.Errorf("a second call through the deleted gateway: %v", err)
	}
	in.NotificationRules.Normal = &[]notificationrules.ActionInput{ruleInput("mention", nil, 0)}
	s.gateways = s.gateways[:1]

	// The limits, at the pointers under /notification_rules; nothing is written.
	writes := len(s.updates)
	other := "CN0000000000G2"
	eleven := make([]notificationrules.ActionInput, 11)
	for i := range eleven {
		eleven[i] = ruleInput("mention", nil, 0)
	}
	for _, c := range []struct {
		name      string
		important []notificationrules.ActionInput
		want      string
	}{
		{"11 actions", eleven, "/notification_rules/important out_of_range"},
		{"direct message", []notificationrules.ActionInput{ruleInput("mention", nil, 0), {Kind: "direct_message"}},
			"/notification_rules/important/1 direct_message_not_allowed"},
		{"90 seconds", []notificationrules.ActionInput{ruleInput("mention", nil, 0), ruleInput("wait", nil, 90)},
			"/notification_rules/important/1/wait_seconds out_of_range"},
		{"only waits", []notificationrules.ActionInput{ruleInput("wait", nil, 60)},
			"/notification_rules/important required"},
		{"no gateway", []notificationrules.ActionInput{ruleInput("call", &other, 0)},
			"/notification_rules/important/0 gateway_required"},
	} {
		in.NotificationRules.Important = &c.important
		_, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in)
		fe, ok := errors.AsType[*FieldError](err)
		if !ok || fe.Pointer+" "+fe.Code != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
	}
	if len(s.updates) != writes {
		t.Errorf("a refused update wrote %d", len(s.updates)-writes)
	}
	s.fail["ListRuleGateways"] = errors.New("db down")
	if _, err := svc.Get(t.Context()); err == nil {
		t.Error("Get without the gateways")
	}
	if _, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, nil, in); err == nil {
		t.Error("Update without the gateways")
	}
}

func TestDirectMessages(t *testing.T) {
	s := newFakeSettings(t)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), clock.NewManual(t0)),
		clock.NewManual(t0))
	o, err := svc.Get(t.Context())
	if err != nil || !o.DirectMessages {
		t.Fatalf("default direct messages = %t, %v", o.DirectMessages, err)
	}
	in := inputOf(o)
	in.DirectMessages = new(false)
	got, err := svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, &o.Version, in)
	if err != nil || got.DirectMessages {
		t.Fatalf("direct messages = %t, %v", got.DirectMessages, err)
	}
	if len(s.audit) != 1 || string(s.audit[0].Diff) != `[{"pointer":"/direct_messages","before":true,"after":false}]` {
		t.Fatalf("audit = %+v", s.audit)
	}
	in = inputOf(got)
	in.Name = "Renamed"
	got, err = svc.Update(t.Context(), actor, audit.TransportAPI, netip.Addr{}, &got.Version, in)
	if err != nil || got.DirectMessages {
		t.Fatalf("omitted setting = %t, %v", got.DirectMessages, err)
	}
}

func TestOrganizationPresentationSettings(t *testing.T) {
	ctx := t.Context()
	s := newFakeSettings(t)
	s.row.DefaultProfile = "MP0000000000AA"
	s.row.MessageLabelExclusions = []string{}
	st := StatusStyle{Emoji: "🔴", Color: "#d32f2f"}
	styles := MessageStatusStyles{Firing: st, Acknowledged: st, Snoozed: st, Resolved: st, Storm: st}
	s.row.MessageStatusStyles, _ = json.Marshal(styles)
	c := clock.NewManual(t0)
	svc := NewService(7, s, audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), c), c)
	first, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in := inputOf(first)
	in.DefaultMessageProfileID = new("mp0000000000ab")
	in.MessageLabelExclusions = &[]string{"pod_*", "instance", "*secret*", "app-name", "k8s.app", "app.kubernetes.io/name", "k8s.*", "русский.ключ", "*"}
	styles.Storm = StatusStyle{Emoji: "⛈️", Color: "#ff00aa"}
	in.MessageStatusStyles = &styles
	update := func(in Input) (Organization, error) {
		return svc.Update(ctx, actor, audit.TransportUI, netip.Addr{}, &first.Version, in)
	}
	for _, tc := range []struct {
		pointer string
		change  func(*Input)
	}{
		{"/default_message_profile_id", func(i *Input) { i.DefaultMessageProfileID = new("bad") }},
		{"/default_message_profile_id", func(i *Input) { i.DefaultMessageProfileID = new("MP0000000000AC") }},
		{"/message_status_styles/firing/emoji", func(i *Input) { i.MessageStatusStyles.Firing.Emoji = "" }},
		{"/message_status_styles/acknowledged/emoji", func(i *Input) { i.MessageStatusStyles.Acknowledged.Emoji = "OK" }},
		{"/message_status_styles/snoozed/emoji", func(i *Input) { i.MessageStatusStyles.Snoozed.Emoji = strings.Repeat("🌩", 9) }},
		{"/message_status_styles/resolved/emoji", func(i *Input) { i.MessageStatusStyles.Resolved.Emoji = "\ufffd" }},
		{"/message_status_styles/storm/emoji", func(i *Input) { i.MessageStatusStyles.Storm.Emoji = "❗🔥" }},
		{"/message_label_exclusions/0", func(i *Input) { i.MessageLabelExclusions = &[]string{"a\x00b"} }},
		{"/message_label_exclusions/0", func(i *Input) { i.MessageLabelExclusions = &[]string{""} }},
		{"/message_label_exclusions/0", func(i *Input) { i.MessageLabelExclusions = &[]string{"a b"} }},
		{"/message_status_styles/resolved/color", func(i *Input) { i.MessageStatusStyles.Resolved.Color = "#abc" }},
		{"/message_label_exclusions/0", func(i *Input) { i.MessageLabelExclusions = &[]string{"[pat]"} }},
		{"/message_label_exclusions/1", func(i *Input) { i.MessageLabelExclusions = &[]string{"pod", "pod"} }},
	} {
		bad := in
		bad.MessageStatusStyles = new(styles)
		tc.change(&bad)
		_, err := update(bad)
		if fe, ok := errors.AsType[*FieldError](err); !ok || fe.Pointer != tc.pointer {
			t.Errorf("want %s, got %v", tc.pointer, err)
		}
	}
	s.hasOverrides = true
	if _, err := update(in); !errors.Is(err, ErrProfileImpactRequired) {
		t.Fatalf("dependent overrides: %v", err)
	}
	s.hasOverrides = false
	for _, method := range []string{"LockDefaultProfile", "HasPresentationOverrides", "InsertAuditEntry"} {
		failed := errors.New("database failure")
		s.fail[method] = failed
		if _, err := update(in); !errors.Is(err, failed) {
			t.Errorf("%s: %v", method, err)
		}
		delete(s.fail, method)
	}
	if len(s.audit)+len(s.updates)+len(s.hints) != 0 || s.row.Version != 1 {
		t.Fatal("a failed save changed the Organization")
	}
	got, err := update(in)
	if err != nil || got.DefaultMessageProfileID != "MP0000000000AB" || got.MessageStatusStyles != styles ||
		!slices.Equal(got.MessageLabelExclusions, *in.MessageLabelExclusions) || len(s.audit) != 1 || len(s.updates) != 1 {
		t.Fatalf("saved %+v, %v", got, err)
	}
	diff := markDiff(t, s.audit[0])
	var paths []string
	for _, d := range diff {
		paths = append(paths, d.Pointer)
	}
	if !slices.Equal(paths, []string{"/default_message_profile_id", "/message_status_styles/storm/emoji", "/message_status_styles/storm/color", "/message_label_exclusions"}) || diff[1].Before != st.Emoji || diff[1].After != styles.Storm.Emoji {
		t.Errorf("diff %+v", diff)
	}
	if _, err := svc.Update(ctx, actor, audit.TransportUI, netip.Addr{}, &got.Version, in); err != nil || len(s.audit) != 1 {
		t.Errorf("no-op: %v", err)
	}
	legacy := inputOf(got)
	legacy.Name = "Renamed"
	again, err := svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, &got.Version, legacy)
	if err != nil || again.DefaultMessageProfileID != got.DefaultMessageProfileID || again.MessageStatusStyles != styles ||
		!slices.Equal(again.MessageLabelExclusions, *in.MessageLabelExclusions) {
		t.Fatalf("legacy input: %+v, %v", again, err)
	}
	legacy.MessageLabelExclusions = &[]string{}
	cleared, err := svc.Update(ctx, actor, audit.TransportAPI, netip.Addr{}, &again.Version, legacy)
	if err != nil || cleared.MessageLabelExclusions == nil || len(cleared.MessageLabelExclusions) != 0 || len(s.buttonUpdates) != 0 {
		t.Errorf("clear exclusions: %+v, %v", cleared, err)
	}
}

func TestOneStatusEmoji(t *testing.T) {
	for _, s := range []string{"🔴", "⛈", "‼️", "☝🏽", "✅", "1️⃣", "🇺🇸", "👩🏿‍💻", "👩‍🦰", "👩‍❤️‍💋‍👩"} {
		if !validStatusEmoji(s) {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range []string{"", "abc", "1", "\ufffd", "🌩🌩", "‼️❗", "🎉🏿", "🏽", "🔥\u200d", "\u200d🔥", "🦰", "🇦", "🇦🇦", "🇺 ", "\u26c8\ufe0f\ufe0f", "👩🏿‍❤️‍💋‍👩"} {
		if validStatusEmoji(s) {
			t.Errorf("accepted %q", s)
		}
	}
}
