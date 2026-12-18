// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package teams holds the Teams of C-25: a name and a slug, each unique among the Teams that are not deleted, a
// description, the people added by hand, the groups of the identity provider whose people are in the Team and the
// Working hours, the Team's own or the Organization's, and its Team mentions, the group that mentions it through each
// Connection whose messenger can mention a group (mentions.go). A Team grants no Permission and limits none
// (ADR-0018). Every change is recorded in the Audit log and announced with the live hint team, and the package exports
// muster_team_info.
// Deleting a Team keeps its row, marked deleted, removes its people, entries and Working hours and leaves the Routes
// and Destinations it owned without an owner, through its own queries, so that the package imports no other domain
// than internal/oidc, whose rule of matching groups it shares.
package teams

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/matchers"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/teams/dbgen"
	usersdb "github.com/muster-io/muster/internal/users/dbgen"
)

// The Audit log actions and resource type, and the live hint, of Teams (C-25.FR-11).
const (
	ActionCreated     = "team.created"
	ActionUpdated     = "team.updated"
	ActionDeleted     = "team.deleted"
	ActionUserAdded   = "team.user_added"
	ActionUserRemoved = "team.user_removed"
	ResourceTeam      = "team"
	Hint              = "team"
)

// The Audit log actions, resource types and live hints of the objects a deleted Team owned, as their own packages
// name them.
const (
	actionRouteUpdated       = "route.updated"
	actionDestinationUpdated = "destination.updated"
	resourceRoute            = "route"
	resourceDestination      = "destination"
	hintRoute                = "route"
	hintDestination          = "destination"
)

// KindTeamEvaluation is the kind of the open_group_updates row that a save of a Team writes (C-25.FR-13), KindTeamName
// that of a rename, whose new name the Root messages of the open Alert Groups that have the Team show (C-29.FR-1),
// KindTeamDestinations that of a change of the Team's Destination entries or of its deletion, which publishes the open
// Alert Groups that have the Team Quietly where they now reach and gives the final edit where no entry names a
// Destination any more (C-26.FR-6, C-25.FR-10), and OpenGroupUpdatesChannel the LISTEN/NOTIFY channel that wakes the
// workers of internal/groups, which claim them.
const (
	KindTeamEvaluation      = "team_evaluation"
	KindTeamName            = "team_name"
	KindTeamDestinations    = "team_destinations"
	OpenGroupUpdatesChannel = "muster_open_group_updates"
)

// SourceByHand is how a person an Admin added is in a Team.
const SourceByHand = "by_hand"

// The limits of a Team, in characters.
const (
	MaxNameLength        = 200
	MaxDescriptionLength = 2000
)

// The codes of FieldError, as the API names them.
const (
	CodeRequired      = "required"
	CodeInvalidFormat = "invalid_format"
	CodeTooLong       = "too_long"
	CodeOutOfRange    = "out_of_range"
	CodeDuplicate     = "duplicate"
	CodeUnknownID     = "unknown_id"
	CodeInvalidRegex  = "invalid_regex"
)

const (
	// uniqueViolation is the SQLSTATE of a unique index that refused a row; nameKey and slugKey are the indexes of the
	// names and the slugs of the Teams that are not deleted.
	uniqueViolation = "23505"
	nameKey         = "teams_name_key"
	slugKey         = "teams_slug_key"
	// deadlockDetected is the SQLSTATE of a transaction PostgreSQL ended to break a deadlock, and deletionAttempts how
	// often a deletion of a Team runs before such an end is returned.
	deadlockDetected = "40P01"
	deletionAttempts = 3
)

// slugFormat is team.slug_format (P-74): 1 to 63 characters — lowercase letters, digits, -, _ and . — starting with
// a letter or a digit, the pattern of the CHECK.
var slugFormat = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

var (
	// ErrNotFound is a Team that does not exist in the Organization or is deleted.
	ErrNotFound = errors.New("no such team")
	// ErrNameTaken is a name another Team that is not deleted has, ignoring case.
	ErrNameTaken = errors.New("another team has this name")
	// ErrSlugTaken is a slug another Team that is not deleted has.
	ErrSlugTaken = errors.New("another team has this slug")
	// ErrVersionMismatch is an If-Match that names another version of the Team.
	ErrVersionMismatch = errors.New("the team changed since it was read")
	// ErrNotInTeam is a removal of a User who is not in the Team.
	ErrNotInTeam = errors.New("the user is not in the team")
	// ErrInUse is the deletion of a Team that has Schedules or owns Escalation chains (team_in_use, P-64);
	// InUseError names them.
	ErrInUse = errors.New("the team has schedules or escalation chains")
)

// Holder is an object that keeps a Team from being deleted: its kind, public_id and name.
type Holder struct {
	Type     string
	PublicID string
	Name     string
}

// HolderSchedule is the kind of a Schedule that holds its Team.
const HolderSchedule = "schedule"

// InUseError is ErrInUse with the objects that hold the Team.
type InUseError struct {
	Holders []Holder
}

func (e *InUseError) Error() string { return ErrInUse.Error() }

func (e *InUseError) Unwrap() error { return ErrInUse }

// FieldError is a field of a request that is not valid, at a JSON pointer of the request body, with a stable code of
// the validation-failed problem.
type FieldError struct {
	Pointer string
	Code    string
	Detail  string
}

func (e *FieldError) Error() string { return e.Pointer + ": " + e.Detail }

// Team is a Team as the API reads it. Own are its own Working hours, nil when it follows the Organization's;
// WorkingHours are the effective ones. Matchers are its Team matchers in their order (C-25.FR-5). DestinationEntries
// are the Destinations of the Team with their Severity conditions by public_id, and Destinations the same Destinations
// by name (C-26.FR-1).
type Team struct {
	ID           int64
	PublicID     string
	Name         string
	Slug         string
	Description  string
	Own          *WorkingHours
	WorkingHours WorkingHours
	Matchers     []Matcher
	IdpEntries   []IdpEntry
	UserCount    int64
	CreatedAt    time.Time
	Version      int64
	// ManagedBy is the tool that keeps the Team as code, nil for none (C-33.FR-11).
	ManagedBy *string

	DestinationEntries []DestinationEntry
	Destinations       []DestinationRef

	// ChainEntries are the Escalation chains of the Team with their Severity conditions by public_id, and Chains the
	// same chains by name (C-32.FR-2).
	ChainEntries []ChainEntry
	Chains       []ChainRef

	// Mentions are the Team mentions of Connections that are not deleted, by Connection name, and MentionConnections
	// the Connections that may have a Destination with the Team's Team mention for each (C-25.FR-8).
	Mentions           []Mention
	MentionConnections []MentionConnection
}

// Matcher is a Team matcher (C-25.FR-5): a condition on one label in the syntax of Route Matchers.
type Matcher struct {
	Label string `json:"label"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// Input is what createTeam and updateTeam write. A nil Description, IdpEntries or DestinationEntries keeps the stored
// one on an update and is empty on a creation; WorkingHours are read only with OwnWorkingHours, and nil keeps the
// Team's own on an update; nil Matchers keep the stored ones on an update and are none on a creation, and others
// replace them as a whole.
type Input struct {
	Name            string
	Slug            string
	Description     *string
	OwnWorkingHours bool
	WorkingHours    *WorkingHours
	Matchers        *[]Matcher
	IdpEntries      *[]IdpEntry
	// DestinationEntries replace the Destinations of the Team as a whole (C-26.FR-1).
	DestinationEntries *[]DestinationEntry
	// ChainEntries replace the Escalation chains of the Team as a whole (C-32.FR-2); nil keeps them on an update and
	// is none on a creation.
	ChainEntries *[]ChainEntry
	// Mentions replace the Team mentions of the Team as a whole (C-25.FR-8); nil keeps them on an update and is none
	// on a creation.
	Mentions *[]MentionInput
	// ManagedBy is the mark of the tool that keeps the Team as code (C-33.FR-11).
	ManagedBy managedby.Input
}

// Person is someone in a Team with their Role, how they are in it, the identity provider entries that matched them and
// the messengers they linked.
type Person struct {
	ID         int64
	PublicID   string
	Name       string
	Login      string
	Role       string
	Sources    []string
	IdpEntries []IdpEntry
	Linked     []LinkedMessenger
}

// LinkedMessenger is an Account link of a person: the type of its Connection and the Connection.
type LinkedMessenger struct {
	Type               string
	ConnectionPublicID string
	ConnectionName     string
}

// ListFilter selects a page of Teams by name: matching Query when it is set, after the position After.
type ListFilter struct {
	Query string
	After *Position
	Limit int
}

// Position is the place of a Team in the list by name: its lowered name and its id.
type Position struct {
	Name string `json:"n"`
	ID   int64  `json:"i"`
}

// Page is a page of Teams; Next, the position to continue after, is nil on the last page.
type Page struct {
	Teams []Team
	Next  *Position
}

// Requester is who asks for a change and how: the actor and the Transport of the Audit log entry, and the client
// address.
type Requester struct {
	Actor     audit.Actor
	Transport audit.Transport
	Address   netip.Addr
}

// WindowCloser closes the active Maintenance windows of the Team objectID that the transaction tx deletes and deletes
// its planned ones, each recorded in the Audit log with the actor, the Transport and the address of the deletion
// (C-34.FR-3, FR-5); internal/runtime wires the Maintenance windows, which this package does not import (ADR-0016).
type WindowCloser interface {
	CloseOnDelete(ctx context.Context, tx dbgen.DBTX, orgID, objectID int64, actor audit.Actor,
		transport audit.Transport, address netip.Addr) error
}

// Queries are the queries of the package, with the insert of the Audit log and the live hint.
type Queries interface {
	GetOrganizationWorkingHours(ctx context.Context, orgID int64) (dbgen.GetOrganizationWorkingHoursRow, error)
	ListTeams(ctx context.Context, arg dbgen.ListTeamsParams) ([]dbgen.ListTeamsRow, error)
	GetTeam(ctx context.Context, arg dbgen.GetTeamParams) (dbgen.GetTeamRow, error)
	LockTeam(ctx context.Context, arg dbgen.LockTeamParams) (int64, error)
	InsertTeam(ctx context.Context, arg dbgen.InsertTeamParams) (int64, error)
	UpdateTeam(ctx context.Context, arg dbgen.UpdateTeamParams) error
	DeleteTeam(ctx context.Context, arg dbgen.DeleteTeamParams) error
	DeleteTeamUsers(ctx context.Context, arg dbgen.DeleteTeamUsersParams) error
	ListTeamSchedules(ctx context.Context, arg dbgen.ListTeamSchedulesParams) ([]dbgen.ListTeamSchedulesRow, error)
	ListTeamOwnedChains(ctx context.Context, arg dbgen.ListTeamOwnedChainsParams) ([]dbgen.ListTeamOwnedChainsRow,
		error)
	ListTeamChains(ctx context.Context, arg dbgen.ListTeamChainsParams) ([]dbgen.ListTeamChainsRow, error)
	ResolveTeamChains(ctx context.Context, arg dbgen.ResolveTeamChainsParams) ([]dbgen.ResolveTeamChainsRow, error)
	DeleteTeamChainsExcept(ctx context.Context, arg dbgen.DeleteTeamChainsExceptParams) error
	UpsertTeamChains(ctx context.Context, arg dbgen.UpsertTeamChainsParams) error
	ReleaseOwnedDestinations(ctx context.Context, arg dbgen.ReleaseOwnedDestinationsParams) (
		[]dbgen.ReleaseOwnedDestinationsRow, error)
	ReleaseOwnedRoutes(ctx context.Context, arg dbgen.ReleaseOwnedRoutesParams) ([]dbgen.ReleaseOwnedRoutesRow, error)
	ListTeamUsers(ctx context.Context, arg dbgen.ListTeamUsersParams) ([]dbgen.ListTeamUsersRow, error)
	ListLinkedMessengers(ctx context.Context, arg dbgen.ListLinkedMessengersParams) (
		[]dbgen.ListLinkedMessengersRow, error)
	LockTeamUser(ctx context.Context, arg dbgen.LockTeamUserParams) (dbgen.LockTeamUserRow, error)
	GetTeamUser(ctx context.Context, arg dbgen.GetTeamUserParams) (dbgen.GetTeamUserRow, error)
	LockTeamMember(ctx context.Context, arg dbgen.LockTeamMemberParams) (dbgen.LockTeamMemberRow, error)
	InsertTeamUser(ctx context.Context, arg dbgen.InsertTeamUserParams) (int64, error)
	DeleteTeamUser(ctx context.Context, arg dbgen.DeleteTeamUserParams) (int64, error)
	DeleteUserTeams(ctx context.Context, arg dbgen.DeleteUserTeamsParams) ([]dbgen.DeleteUserTeamsRow, error)
	ListTeamInfo(ctx context.Context, orgID int64) ([]dbgen.ListTeamInfoRow, error)
	ListTeamMatchers(ctx context.Context, arg dbgen.ListTeamMatchersParams) ([]dbgen.ListTeamMatchersRow, error)
	DeleteTeamMatchers(ctx context.Context, arg dbgen.DeleteTeamMatchersParams) error
	InsertTeamMatchers(ctx context.Context, arg dbgen.InsertTeamMatchersParams) error
	LockTeamsVersion(ctx context.Context, orgID int64) (int64, error)
	BumpTeamsVersion(ctx context.Context, orgID int64) error
	InsertTeamUpdate(ctx context.Context, arg dbgen.InsertTeamUpdateParams) error
	NotifyOpenGroupUpdates(ctx context.Context, channel string) error
	GetTeamLabel(ctx context.Context, orgID int64) (string, error)
	ListTeamLabelValues(ctx context.Context, arg dbgen.ListTeamLabelValuesParams) ([]dbgen.ListTeamLabelValuesRow,
		error)
	ClearByHand(ctx context.Context, arg dbgen.ClearByHandParams) (int64, error)
	ListTeamIdpEntries(ctx context.Context, arg dbgen.ListTeamIdpEntriesParams) ([]dbgen.ListTeamIdpEntriesRow, error)
	DeleteTeamIdpEntries(ctx context.Context, arg dbgen.DeleteTeamIdpEntriesParams) error
	InsertTeamIdpEntries(ctx context.Context, arg dbgen.InsertTeamIdpEntriesParams) error
	ListIdpEntryClaims(ctx context.Context, orgID int64) ([]string, error)
	ListIdpEntries(ctx context.Context, orgID int64) ([]dbgen.ListIdpEntriesRow, error)
	LockUserMemberships(ctx context.Context, arg dbgen.LockUserMembershipsParams) (
		[]dbgen.LockUserMembershipsRow, error)
	GetMember(ctx context.Context, arg dbgen.GetMemberParams) (dbgen.GetMemberRow, error)
	DeleteUserRowsOfDeletedTeams(ctx context.Context, arg dbgen.DeleteUserRowsOfDeletedTeamsParams) (int64, error)
	JoinThroughIdp(ctx context.Context, arg dbgen.JoinThroughIdpParams) error
	SetIdpMatches(ctx context.Context, arg dbgen.SetIdpMatchesParams) error
	LeaveThroughIdp(ctx context.Context, arg dbgen.LeaveThroughIdpParams) error
	ListTeamDestinations(ctx context.Context, arg dbgen.ListTeamDestinationsParams) ([]dbgen.ListTeamDestinationsRow,
		error)
	ResolveTeamDestinations(ctx context.Context, arg dbgen.ResolveTeamDestinationsParams) (
		[]dbgen.ResolveTeamDestinationsRow, error)
	DeleteTeamDestinations(ctx context.Context, arg dbgen.DeleteTeamDestinationsParams) error
	DropDeletedTeamDestinations(ctx context.Context, arg dbgen.DropDeletedTeamDestinationsParams) error
	UpsertTeamDestinations(ctx context.Context, arg dbgen.UpsertTeamDestinationsParams) error
	DeleteAllTeamDestinations(ctx context.Context, arg dbgen.DeleteAllTeamDestinationsParams) error
	SyncTeamWebhookReach(ctx context.Context, arg dbgen.SyncTeamWebhookReachParams) error
	InsertTeamDestinationsUpdate(ctx context.Context, arg dbgen.InsertTeamDestinationsUpdateParams) error
	LockTeamMembership(ctx context.Context, arg dbgen.LockTeamMembershipParams) error
	ListTeamMentions(ctx context.Context, arg dbgen.ListTeamMentionsParams) ([]dbgen.ListTeamMentionsRow, error)
	ListMentionConnections(ctx context.Context, orgID int64) ([]dbgen.ListMentionConnectionsRow, error)
	ResolveMentionConnections(ctx context.Context, arg dbgen.ResolveMentionConnectionsParams) (
		[]dbgen.ResolveMentionConnectionsRow, error)
	DeleteTeamMentions(ctx context.Context, arg dbgen.DeleteTeamMentionsParams) error
	InsertTeamMentions(ctx context.Context, arg dbgen.InsertTeamMentionsParams) error
	GetTeamMention(ctx context.Context, arg dbgen.GetTeamMentionParams) (dbgen.GetTeamMentionRow, error)
	// AddTeamEntry adds the Mention entry "Team {Team}" to a Destination the Team names (mentions.AddTeamEntry).
	AddTeamEntry(ctx context.Context, org, destinationID, teamID int64, teamPublicID string, now time.Time) (
		mentions.TeamEntry, bool, error)
	audit.Store
	Notify(ctx context.Context, h db.Hint) error
	// DB is the pool or the transaction the queries run on, which the Maintenance windows of a deleted Team are
	// closed in.
	DB() dbgen.DBTX
}

// Store runs the queries alone, in one transaction, or in a caller's transaction tx (On).
type Store interface {
	Queries
	InTx(ctx context.Context, f func(Queries) error) error
	On(tx dbgen.DBTX) Queries
}

// NewStore is the Store over the main pool.
func NewStore(pool *pgxpool.Pool) Store {
	return pgStore{pgQueries: newQueries(pool), pool: pool}
}

type pgQueries struct {
	*dbgen.Queries
	audit.Store
	exec dbgen.DBTX
}

func newQueries(d dbgen.DBTX) pgQueries {
	return pgQueries{Queries: dbgen.New(d), Store: audit.NewStore(d), exec: d}
}

func (q pgQueries) Notify(ctx context.Context, h db.Hint) error {
	return db.NotifyHint(ctx, q.exec, h)
}

func (q pgQueries) DB() dbgen.DBTX { return q.exec }

func (q pgQueries) AddTeamEntry(ctx context.Context, org, destinationID, teamID int64, teamPublicID string,
	now time.Time) (mentions.TeamEntry, bool, error) {
	return mentions.AddTeamEntry(ctx, q.exec, org, destinationID, teamID, teamPublicID, now)
}

type pgStore struct {
	pgQueries
	pool *pgxpool.Pool
}

func (pgStore) On(tx dbgen.DBTX) Queries { return newQueries(tx) }

func (s pgStore) InTx(ctx context.Context, f func(Queries) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return f(newQueries(tx))
	})
}

// Config is what a Service needs: the Organization, the Store, the Audit log writer and the business clock, which
// dates the rows, and the Maintenance windows that the deletion of a Team closes; nil closes none.
type Config struct {
	OrgID    int64
	Store    Store
	Audit    *audit.Writer
	Business clock.Clock
	Windows  WindowCloser
}

// Service holds the Teams of the Organization.
type Service struct {
	orgID   int64
	store   Store
	audit   *audit.Writer
	clock   clock.Clock
	windows WindowCloser

	// info holds the muster_team_info series this replica exports, by public_id to name.
	infoMu sync.Mutex
	info   map[string]string
	// infoChanged wakes RunInfo.
	infoChanged chan struct{}
}

// New returns the Service of the Organization in cfg.
func New(cfg Config) *Service {
	return &Service{orgID: cfg.OrgID, store: cfg.Store, audit: cfg.Audit, clock: cfg.Business, windows: cfg.Windows,
		info: map[string]string{}, infoChanged: make(chan struct{}, 1)}
}

// teamRow is a row of a Team as every read gives it.
type teamRow struct {
	ID              int64
	PublicID        string
	Name            string
	Slug            string
	Description     string
	OwnWorkingHours bool
	WorkingDays     []string
	WorkingStart    pgtype.Text
	WorkingEnd      pgtype.Text
	WorkingTimeZone pgtype.Text
	CreatedAt       time.Time
	Version         int64
	ManagedBy       pgtype.Text
	UserCount       int64
}

// teamOf is the Team of a row with the Organization's Working hours org and its identity provider entries.
func teamOf(r teamRow, org WorkingHours, entries []IdpEntry) Team {
	t := Team{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Slug: r.Slug, Description: r.Description,
		IdpEntries: nonNilEntries(entries), UserCount: r.UserCount, CreatedAt: r.CreatedAt.UTC(), Version: r.Version,
		ManagedBy: managedby.Of(r.ManagedBy)}
	if r.OwnWorkingHours {
		t.Own = &WorkingHours{Days: r.WorkingDays, Start: r.WorkingStart.String, End: r.WorkingEnd.String,
			TimeZone: r.WorkingTimeZone.String}
	}
	t.WorkingHours = Effective(t, org)
	return t
}

// organizationHours reads the Organization's Working hours.
func (s *Service) organizationHours(ctx context.Context, q Queries) (WorkingHours, error) {
	r, err := q.GetOrganizationWorkingHours(ctx, s.orgID)
	if err != nil {
		return WorkingHours{}, fmt.Errorf("read the working hours of the organization: %w", err)
	}
	return WorkingHours{Days: r.WorkingDays, Start: r.WorkdayStart, End: r.WorkdayEnd, TimeZone: r.TimeZone}, nil
}

// OrganizationHours reads the Organization's Working hours, which every Team without its own follows.
func (s *Service) OrganizationHours(ctx context.Context) (WorkingHours, error) {
	return s.organizationHours(ctx, s.store)
}

// List lists a page of the Teams that are not deleted, by name.
func (s *Service) List(ctx context.Context, f ListFilter) (Page, error) {
	limit := min(max(f.Limit, 1), 500)
	p := dbgen.ListTeamsParams{OrgID: s.orgID, PageSize: int32(limit) + 1}
	if q := strings.TrimSpace(f.Query); q != "" {
		p.Q = pgtype.Text{String: q, Valid: true}
	}
	if f.After != nil {
		p.AfterName = pgtype.Text{String: f.After.Name, Valid: true}
		p.AfterID = pgtype.Int8{Int64: f.After.ID, Valid: true}
	}
	org, err := s.organizationHours(ctx, s.store)
	if err != nil {
		return Page{}, err
	}
	rows, err := s.store.ListTeams(ctx, p)
	if err != nil {
		return Page{}, fmt.Errorf("list the teams: %w", err)
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows[:min(len(rows), limit)] {
		ids = append(ids, r.ID)
	}
	entries, err := s.idpEntries(ctx, s.store, ids)
	if err != nil {
		return Page{}, err
	}
	page := Page{Teams: make([]Team, 0, min(len(rows), limit))}
	for i, r := range rows {
		if i == limit {
			// The cursor carries the name as the database lowers it, the key the list is sorted by.
			last := rows[limit-1]
			page.Next = &Position{Name: last.SortName, ID: last.ID}
			break
		}
		page.Teams = append(page.Teams, teamOf(teamRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Slug: r.Slug,
			Description: r.Description, OwnWorkingHours: r.OwnWorkingHours, WorkingDays: r.WorkingDays,
			WorkingStart: r.WorkingStart, WorkingEnd: r.WorkingEnd, WorkingTimeZone: r.WorkingTimeZone,
			CreatedAt: r.CreatedAt, Version: r.Version, ManagedBy: r.ManagedBy, UserCount: r.UserCount}, org,
			entries[r.ID]))
	}
	if err := s.withMatchers(ctx, s.store, page.Teams); err != nil {
		return Page{}, err
	}
	if err := s.withDestinations(ctx, s.store, page.Teams); err != nil {
		return Page{}, err
	}
	if err := s.withChains(ctx, s.store, page.Teams); err != nil {
		return Page{}, err
	}
	if err := s.withMentions(ctx, s.store, page.Teams); err != nil {
		return Page{}, err
	}
	return page, nil
}

// withMatchers sets the Team matchers of each Team, none for a Team without them.
func (s *Service) withMatchers(ctx context.Context, q Queries, list []Team) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]int64, len(list))
	index := make(map[int64]int, len(list))
	for i, t := range list {
		ids[i], index[t.ID] = t.ID, i
		list[i].Matchers = []Matcher{}
	}
	rows, err := q.ListTeamMatchers(ctx, dbgen.ListTeamMatchersParams{OrgID: s.orgID, TeamIds: ids})
	if err != nil {
		return fmt.Errorf("list the team matchers: %w", err)
	}
	for _, r := range rows {
		if i, ok := index[r.TeamID]; ok {
			list[i].Matchers = append(list[i].Matchers, Matcher{Label: r.Label, Op: r.Op, Value: r.Value})
		}
	}
	return nil
}

// Get reads the Team publicID; a deleted or unknown one is ErrNotFound.
func (s *Service) Get(ctx context.Context, publicID string) (Team, error) {
	return s.get(ctx, s.store, publicID)
}

func (s *Service) get(ctx context.Context, q Queries, publicID string) (Team, error) {
	id, err := publicid.Parse(publicid.Team, publicID)
	if err != nil {
		return Team{}, ErrNotFound
	}
	r, err := q.GetTeam(ctx, dbgen.GetTeamParams{OrgID: s.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Team{}, ErrNotFound
	}
	if err != nil {
		return Team{}, fmt.Errorf("read the team %s: %w", id, err)
	}
	org, err := s.organizationHours(ctx, q)
	if err != nil {
		return Team{}, err
	}
	entries, err := s.idpEntries(ctx, q, []int64{r.ID})
	if err != nil {
		return Team{}, err
	}
	out := []Team{teamOf(teamRow(r), org, entries[r.ID])}
	if err := s.withMatchers(ctx, q, out); err != nil {
		return Team{}, err
	}
	if err := s.withDestinations(ctx, q, out); err != nil {
		return Team{}, err
	}
	if err := s.withChains(ctx, q, out); err != nil {
		return Team{}, err
	}
	if err := s.withMentions(ctx, q, out); err != nil {
		return Team{}, err
	}
	return out[0], nil
}

func nonNilEntries(entries []IdpEntry) []IdpEntry {
	if entries == nil {
		return []IdpEntry{}
	}
	return entries
}

// lock locks the Team publicID for a change and reads it.
func (s *Service) lock(ctx context.Context, q Queries, publicID string) (Team, error) {
	id, err := publicid.Parse(publicid.Team, publicID)
	if err != nil {
		return Team{}, ErrNotFound
	}
	if _, err := q.LockTeam(ctx, dbgen.LockTeamParams{OrgID: s.orgID, PublicID: id}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Team{}, ErrNotFound
		}
		return Team{}, fmt.Errorf("lock the team %s: %w", id, err)
	}
	return s.get(ctx, q, id)
}

// check refuses an Input that is not valid, with the pointer of the field: the name, the slug (team.slug_format), the
// description, the identity provider entries and the Working hours when they are given with own_working_hours. It
// returns the input normalized.
func check(in Input) (Input, error) {
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "":
		return in, &FieldError{Pointer: "/name", Code: CodeRequired, Detail: "The name is empty."}
	case utf8.RuneCountInString(in.Name) > MaxNameLength:
		return in, &FieldError{Pointer: "/name", Code: CodeTooLong,
			Detail: fmt.Sprintf("The name is longer than %d characters.", MaxNameLength)}
	case !slugFormat.MatchString(in.Slug):
		return in, &FieldError{Pointer: "/slug", Code: CodeInvalidFormat,
			Detail: "The slug is 1 to 63 characters — lowercase letters, digits, -, _ and . — starting with a letter " +
				"or a digit."}
	case in.Description != nil && utf8.RuneCountInString(*in.Description) > MaxDescriptionLength:
		return in, &FieldError{Pointer: "/description", Code: CodeTooLong,
			Detail: fmt.Sprintf("The description is longer than %d characters.", MaxDescriptionLength)}
	case in.ManagedBy.Check() != nil:
		return in, &FieldError{Pointer: managedby.Pointer, Code: CodeInvalidFormat, Detail: managedby.Detail}
	}
	if in.Matchers != nil {
		for i, m := range *in.Matchers {
			if err := checkMatcher(i, m); err != nil {
				return in, err
			}
		}
	}
	if in.IdpEntries != nil {
		entries, err := checkIdpEntries(*in.IdpEntries)
		if err != nil {
			return in, err
		}
		in.IdpEntries = &entries
	}
	if !in.OwnWorkingHours {
		in.WorkingHours = nil
		return in, nil
	}
	if in.WorkingHours != nil {
		w, err := in.WorkingHours.Validate("/working_hours")
		if err != nil {
			return in, err
		}
		in.WorkingHours = &w
	}
	return in, nil
}

// checkMatcher refuses the Team matcher at index i whose label is empty, whose operator is not one of Alertmanager's,
// or whose regular expression does not compile, compiled as the classification compiles it.
func checkMatcher(i int, m Matcher) error {
	pointer := "/matchers/" + strconv.Itoa(i)
	if m.Label == "" {
		return &FieldError{Pointer: pointer + "/label", Code: CodeInvalidFormat, Detail: "The label name is empty."}
	}
	if _, err := matchers.New(m.Label, matchers.Op(m.Op), m.Value); err != nil {
		if re, ok := errors.AsType[*matchers.RegexpError](err); ok {
			return &FieldError{Pointer: pointer + "/value", Code: CodeInvalidRegex, Detail: re.Error()}
		}
		return &FieldError{Pointer: pointer + "/op", Code: CodeInvalidFormat,
			Detail: "The operator is one of =, !=, =~ and !~."}
	}
	return nil
}

// writeMatchers replaces the Team matchers of the Team id with ms.
func (s *Service) writeMatchers(ctx context.Context, q Queries, id int64, ms []Matcher) error {
	if err := q.DeleteTeamMatchers(ctx, dbgen.DeleteTeamMatchersParams{OrgID: s.orgID, TeamID: id}); err != nil {
		return fmt.Errorf("remove the team matchers: %w", err)
	}
	if len(ms) == 0 {
		return nil
	}
	p := dbgen.InsertTeamMatchersParams{OrgID: s.orgID, TeamID: id}
	for _, m := range ms {
		p.Labels = append(p.Labels, m.Label)
		p.Ops = append(p.Ops, m.Op)
		p.MatcherValues = append(p.MatcherValues, m.Value)
	}
	if err := q.InsertTeamMatchers(ctx, p); err != nil {
		return fmt.Errorf("write the team matchers: %w", err)
	}
	return nil
}

// lockVersion locks the Organization's row before a change of a Team, ahead of the Team's own row (LockTeamsVersion),
// so that the change can raise organizations.teams_version, the stamp of the classification (C-25.FR-5).
func (s *Service) lockVersion(ctx context.Context, q Queries) error {
	if _, err := q.LockTeamsVersion(ctx, s.orgID); err != nil {
		return fmt.Errorf("lock the teams of the organization: %w", err)
	}
	return nil
}

// bumpVersion raises organizations.teams_version after a change of a Team, so that every replica classifies the next
// Alerts with it (C-25.FR-5).
func (s *Service) bumpVersion(ctx context.Context, q Queries) error {
	if err := q.BumpTeamsVersion(ctx, s.orgID); err != nil {
		return fmt.Errorf("raise the version of the teams: %w", err)
	}
	return nil
}

// requestEvaluation, in the transaction of a save of the Team id that can bring it Alerts it did not have — its
// creation, a changed slug or changed Team matchers — asks the workers of internal/groups to evaluate the firing
// Alerts of the open Alert Groups again (C-25.FR-13): one open_group_updates row team_evaluation with the Team,
// requested at the business time of the save, and a notification that wakes them once the transaction commits, so
// that a crash after the save loses nothing.
func (s *Service) requestEvaluation(ctx context.Context, q Queries, id int64, now time.Time) error {
	if err := s.requestUpdate(ctx, q, KindTeamEvaluation, id, now); err != nil {
		return fmt.Errorf("evaluate the open alert groups for the team: %w", err)
	}
	return nil
}

// requestRename, in the transaction of a save of the Team id that changes its name, asks the workers of
// internal/groups to re-render the Root messages of the open Alert Groups that have the Team, which show its name
// (C-29.FR-1): one open_group_updates row team_name with the Team, requested at the business time of the save, and a
// notification that wakes them once the transaction commits.
func (s *Service) requestRename(ctx context.Context, q Queries, id int64, now time.Time) error {
	if err := s.requestUpdate(ctx, q, KindTeamName, id, now); err != nil {
		return fmt.Errorf("re-render the open root messages for the team's name: %w", err)
	}
	return nil
}

// changeDestinations takes the membership lock of the Team exclusively after locking its row and then runs write,
// which changes the Team's Destination entries and returns the Destinations whose entry it added or changed, and asks
// the workers of internal/groups to apply the change to the open Alert Groups that have the Team (C-26.FR-6,
// C-25.FR-10): one open_group_updates row team_destinations with the Team and each such Destination, which may add
// that entry to their reach, or one with the Team alone when there is none, which only gives the final edits, each
// requested at the business time of the change, and a notification that wakes the workers once the transaction
// commits. An Enqueue that reads the Team's entries takes the lock shared, so it either commits before the change,
// and the rows then reach its Alert Group, or reads the entries the change wrote. Events cannot wait for
// the worker, which re-renders without a lifecycle event. Record their recipients in this save (C-15.FR-2).
func (s *Service) changeDestinations(ctx context.Context, q Queries, before Team, now time.Time,
	write func() ([]int64, error)) error {
	id := before.ID
	if err := q.LockTeamMembership(ctx, dbgen.LockTeamMembershipParams{LockClass: db.TeamMembershipLockClass,
		TeamID: id}); err != nil {
		return fmt.Errorf("lock the destinations of the team: %w", err)
	}
	touched, err := write()
	if err != nil {
		return err
	}
	p := dbgen.SyncTeamWebhookReachParams{OrgID: s.orgID, TeamID: id, Touched: touched}
	for _, e := range before.DestinationEntries {
		p.BeforeIds = append(p.BeforeIds, e.DestinationID)
	}
	if err := q.SyncTeamWebhookReach(ctx, p); err != nil {
		return fmt.Errorf("record the outgoing webhook event recipients of the team: %w", err)
	}
	scopes := []pgtype.Int8{{}}
	if len(touched) > 0 {
		scopes = scopes[:0]
		for _, d := range touched {
			scopes = append(scopes, pgtype.Int8{Int64: d, Valid: true})
		}
	}
	for _, d := range scopes {
		if err := q.InsertTeamDestinationsUpdate(ctx, dbgen.InsertTeamDestinationsUpdateParams{OrgID: s.orgID,
			TeamID: pgtype.Int8{Int64: id, Valid: true}, DestinationID: d, RequestedAt: now}); err != nil {
			return fmt.Errorf("apply the destinations of the team to its open alert groups: %w", err)
		}
	}
	if err := q.NotifyOpenGroupUpdates(ctx, OpenGroupUpdatesChannel); err != nil {
		return fmt.Errorf("wake the open alert group update workers: %w", err)
	}
	return nil
}

// requestUpdate inserts the open_group_updates row of kind for the Team id and wakes the workers.
func (s *Service) requestUpdate(ctx context.Context, q Queries, kind string, id int64, now time.Time) error {
	if err := q.InsertTeamUpdate(ctx, dbgen.InsertTeamUpdateParams{OrgID: s.orgID, Kind: kind,
		TeamID: pgtype.Int8{Int64: id, Valid: true}, RequestedAt: now}); err != nil {
		return err
	}
	if err := q.NotifyOpenGroupUpdates(ctx, OpenGroupUpdatesChannel); err != nil {
		return fmt.Errorf("wake the open alert group update workers: %w", err)
	}
	return nil
}

// missingHours is the refusal of own Working hours that are not given and not stored.
func missingHours() *FieldError {
	return &FieldError{Pointer: "/working_hours", Code: CodeRequired,
		Detail: "A Team with its own Working hours needs them: days, a start, an end and a time zone."}
}

// Create creates a Team, and requests in its transaction the evaluation of the open Alert Groups, which brings the
// Team those of its Alerts (C-25.FR-13). A name or a slug another Team that is not deleted has is ErrNameTaken or
// ErrSlugTaken.
func (s *Service) Create(ctx context.Context, r Requester, in Input) (Team, error) {
	in, err := check(in)
	if err != nil {
		return Team{}, err
	}
	if in.OwnWorkingHours && in.WorkingHours == nil {
		return Team{}, missingHours()
	}
	var created Team
	err = s.store.InTx(ctx, func(q Queries) error {
		if err := s.lockVersion(ctx, q); err != nil {
			return err
		}
		description := ""
		if in.Description != nil {
			description = *in.Description
		}
		var dests map[string]teamDestination
		if in.DestinationEntries != nil {
			var err error
			if dests, err = s.resolveDestinations(ctx, q, *in.DestinationEntries); err != nil {
				return err
			}
		}
		var mentions []teamMention
		if in.Mentions != nil {
			var err error
			if mentions, _, err = s.resolveMentions(ctx, q, *in.Mentions, nil); err != nil {
				return err
			}
		}
		var chains map[string]teamChain
		if in.ChainEntries != nil {
			var err error
			if chains, err = s.resolveChains(ctx, q, *in.ChainEntries); err != nil {
				return err
			}
		}
		now := s.clock.Now().UTC()
		p := dbgen.InsertTeamParams{OrgID: s.orgID, PublicID: publicid.New(publicid.Team), Name: in.Name,
			Slug: in.Slug, Description: description, OwnWorkingHours: in.OwnWorkingHours,
			ManagedBy: managedby.Text(in.ManagedBy.Apply(nil)), Now: now}
		setHours(&p.WorkingDays, &p.WorkingStart, &p.WorkingEnd, &p.WorkingTimeZone, in.WorkingHours)
		id, err := q.InsertTeam(ctx, p)
		if err != nil {
			return fmt.Errorf("create the team: %w", taken(err))
		}
		if in.Matchers != nil {
			if err := s.writeMatchers(ctx, q, id, *in.Matchers); err != nil {
				return err
			}
		}
		if in.IdpEntries != nil {
			if err := s.replaceIdpEntries(ctx, q, id, *in.IdpEntries); err != nil {
				return err
			}
		}
		if err := s.addTeamEntries(ctx, q, r, id, p.PublicID, nil, dests, now); err != nil {
			return err
		}
		if _, err := s.writeDestinations(ctx, q, id, nil, dests, now); err != nil {
			return err
		}
		if len(mentions) > 0 {
			if err := s.writeMentions(ctx, q, id, mentions, now); err != nil {
				return err
			}
		}
		if len(chains) > 0 {
			if err := s.writeChains(ctx, q, id, chains, now); err != nil {
				return err
			}
		}
		if err := s.bumpVersion(ctx, q); err != nil {
			return err
		}
		if err := s.requestEvaluation(ctx, q, id, now); err != nil {
			return err
		}
		if created, err = s.get(ctx, q, p.PublicID); err != nil {
			return err
		}
		if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionCreated, Resource: resourceOf(created), Diff: audit.Created(viewOf(created)),
			SourceAddress: r.Address}); err != nil {
			return err
		}
		if err := q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: Hint, ID: created.PublicID}); err != nil {
			return err
		}
		return s.notifyChains(ctx, q, nil, created.ChainEntries, false)
	})
	if err != nil {
		return Team{}, err
	}
	s.exportInfo(created.PublicID, created.Name)
	return created, nil
}

// setHours sets the Working hours columns of a write from w, all null for none.
func setHours(days *[]string, start, end, zone *pgtype.Text, w *WorkingHours) {
	if w == nil {
		return
	}
	*days = w.Days
	*start = pgtype.Text{String: w.Start, Valid: true}
	*end = pgtype.Text{String: w.End, Valid: true}
	*zone = pgtype.Text{String: w.TimeZone, Valid: true}
}

// Update replaces the configured fields of the Team publicID; a non-nil version must be its current one (If-Match).
// An update that changes nothing writes nothing. A changed slug or changed Team matchers request in the transaction
// the evaluation of the open Alert Groups (C-25.FR-13); a change of the name, the description or the Working hours
// does not. A changed name requests the re-render of the Root messages of the open Alert Groups that have the Team
// (C-29.FR-1), and changed Destination entries the row team_destinations, under the Team's membership lock
// (C-26.FR-6). Team mentions are checked against what each Connection can mention now, an unchanged stored one kept
// whatever its Connection can mention, and replaced as a whole when they changed (C-25.FR-8); they request neither.
func (s *Service) Update(ctx context.Context, r Requester, publicID string, version *int64, in Input) (Team, error) {
	in, err := check(in)
	if err != nil {
		return Team{}, err
	}
	var before, updated Team
	err = s.store.InTx(ctx, func(q Queries) error {
		if err := s.lockVersion(ctx, q); err != nil {
			return err
		}
		var err error
		if before, err = s.lock(ctx, q, publicID); err != nil {
			return err
		}
		if version != nil && *version != before.Version {
			return ErrVersionMismatch
		}
		next := before
		next.Name, next.Slug, next.Own = in.Name, in.Slug, in.WorkingHours
		next.ManagedBy = in.ManagedBy.Apply(before.ManagedBy)
		if in.Description != nil {
			next.Description = *in.Description
		}
		if in.Matchers != nil {
			next.Matchers = *in.Matchers
		}
		if in.IdpEntries != nil {
			next.IdpEntries = *in.IdpEntries
		}
		var dests map[string]teamDestination
		if in.DestinationEntries != nil {
			if dests, err = s.resolveDestinations(ctx, q, *in.DestinationEntries); err != nil {
				return err
			}
			next.DestinationEntries = entriesOf(dests)
		}
		var chains map[string]teamChain
		if in.ChainEntries != nil {
			if chains, err = s.resolveChains(ctx, q, *in.ChainEntries); err != nil {
				return err
			}
			next.ChainEntries = chainEntriesOf(chains)
		}
		var mentions []teamMention
		if in.Mentions != nil {
			var inputs []MentionInput
			stored := mentionInputs(before.Mentions)
			if mentions, inputs, err = s.resolveMentions(ctx, q, *in.Mentions, stored); err != nil {
				return err
			}
			next.Mentions = make([]Mention, len(inputs))
			for i, m := range inputs {
				next.Mentions[i] = Mention{MentionInput: m}
			}
		}
		if in.OwnWorkingHours && next.Own == nil {
			if before.Own == nil {
				return missingHours()
			}
			next.Own = before.Own
		}
		changes := audit.Diff(viewOf(before), viewOf(next))
		if len(changes) == 0 {
			updated = before
			return nil
		}
		now := s.clock.Now().UTC()
		p := dbgen.UpdateTeamParams{OrgID: s.orgID, ID: before.ID, Name: next.Name, Slug: next.Slug,
			Description: next.Description, OwnWorkingHours: next.Own != nil, ManagedBy: managedby.Text(next.ManagedBy),
			Now: now}
		setHours(&p.WorkingDays, &p.WorkingStart, &p.WorkingEnd, &p.WorkingTimeZone, next.Own)
		if err := q.UpdateTeam(ctx, p); err != nil {
			return fmt.Errorf("update the team %s: %w", before.PublicID, taken(err))
		}
		matchersChanged := !slices.Equal(before.Matchers, next.Matchers)
		if matchersChanged {
			if err := s.writeMatchers(ctx, q, before.ID, next.Matchers); err != nil {
				return err
			}
		}
		// A change of the entries changes nobody's membership until their next sign-in or re-check (C-25.FR-4).
		if !slices.Equal(before.IdpEntries, next.IdpEntries) {
			if err := s.replaceIdpEntries(ctx, q, before.ID, next.IdpEntries); err != nil {
				return err
			}
		}
		if in.Mentions != nil && !slices.Equal(mentionInputs(before.Mentions), mentionInputs(next.Mentions)) {
			if err := s.writeMentions(ctx, q, before.ID, mentions, now); err != nil {
				return err
			}
		}
		if chains != nil && !slices.Equal(before.ChainEntries, next.ChainEntries) {
			if err := s.writeChains(ctx, q, before.ID, chains, now); err != nil {
				return err
			}
		}
		if dests != nil && !slices.Equal(before.DestinationEntries, next.DestinationEntries) {
			if err := s.addTeamEntries(ctx, q, r, before.ID, before.PublicID, before.DestinationEntries, dests,
				now); err != nil {
				return err
			}
			if err := s.changeDestinations(ctx, q, before, now, func() ([]int64, error) {
				return s.writeDestinations(ctx, q, before.ID, before.DestinationEntries, dests, now)
			}); err != nil {
				return err
			}
		}
		if err := s.bumpVersion(ctx, q); err != nil {
			return err
		}
		if matchersChanged || next.Slug != before.Slug {
			if err := s.requestEvaluation(ctx, q, before.ID, now); err != nil {
				return err
			}
		}
		if next.Name != before.Name {
			if err := s.requestRename(ctx, q, before.ID, now); err != nil {
				return err
			}
		}
		if updated, err = s.get(ctx, q, before.PublicID); err != nil {
			return err
		}
		if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionUpdated, Resource: resourceOf(updated), Diff: changes, SourceAddress: r.Address}); err != nil {
			return err
		}
		if err := q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: Hint, ID: updated.PublicID}); err != nil {
			return err
		}
		// A chain of the Team reads its name and slug and writes in its Destinations; a chain the Team owns reads its
		// name and slug as its owning Team and as the Team its "whole Team" steps Page by default.
		renamed := before.Name != updated.Name || before.Slug != updated.Slug
		var owned []string
		if renamed {
			rows, err := q.ListTeamOwnedChains(ctx, dbgen.ListTeamOwnedChainsParams{OrgID: s.orgID,
				TeamID: pgtype.Int8{Int64: before.ID, Valid: true}})
			if err != nil {
				return fmt.Errorf("list the escalation chains of the team %s: %w", before.PublicID, err)
			}
			for _, c := range rows {
				owned = append(owned, c.PublicID)
			}
		}
		return s.notifyChains(ctx, q, before.ChainEntries, updated.ChainEntries,
			renamed || !slices.Equal(before.DestinationEntries, updated.DestinationEntries), owned...)
	})
	if err != nil {
		return Team{}, err
	}
	if updated.Name != before.Name {
		s.exportInfo(updated.PublicID, updated.Name)
	}
	return updated, nil
}

// Delete deletes the Team publicID (C-25.FR-10); a non-nil version must be its current one. A Team that has Schedules
// or owns Escalation chains is refused with InUseError, read under the lock that every change of its Schedules takes
// and that a save of a chain naming it as its owner waits for (P-64); the chains the Team names leave it. The row stays,
// marked deleted, for the names that point at it, and its name and slug are free at once; its people, Working hours and
// Team mentions are removed, and the Destinations, then the Routes, it owned are left without an owner, each with a new version and
// its own Audit log entry by the system, in the same transaction. Then its active Maintenance windows are closed and
// its planned ones deleted, each in the Audit log as this deletion (C-34.FR-3). Its Destination entries are removed
// after them, under its membership lock, with the row team_destinations that gives their final edits to the open Alert
// Groups that had the Team wherever no other entry names them (C-25.FR-10, C-26.FR-6). A deadlock PostgreSQL detects
// against a transaction that changes several Alert Groups (see the close of the Maintenance windows) rolls the
// deletion back, and it is run again, up to deletionAttempts times, rather than refused.
func (s *Service) Delete(ctx context.Context, r Requester, publicID string, version *int64) error {
	var (
		before Team
		err    error
	)
	for attempt := 1; ; attempt++ {
		before, err = s.delete(ctx, r, publicID, version)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != deadlockDetected ||
			attempt == deletionAttempts {
			break
		}
	}
	if err != nil {
		return err
	}
	s.unexportInfo(before.PublicID)
	return nil
}

// delete deletes the Team publicID in one transaction and returns it as it was (Delete).
func (s *Service) delete(ctx context.Context, r Requester, publicID string, version *int64) (Team, error) {
	var before Team
	err := s.store.InTx(ctx, func(q Queries) error {
		if err := s.lockVersion(ctx, q); err != nil {
			return err
		}
		var err error
		if before, err = s.lock(ctx, q, publicID); err != nil {
			return err
		}
		if version != nil && *version != before.Version {
			return ErrVersionMismatch
		}
		schedules, err := q.ListTeamSchedules(ctx, dbgen.ListTeamSchedulesParams{OrgID: s.orgID, TeamID: before.ID})
		if err != nil {
			return fmt.Errorf("list the schedules of the team %s: %w", before.PublicID, err)
		}
		owner := pgtype.Int8{Int64: before.ID, Valid: true}
		chains, err := q.ListTeamOwnedChains(ctx, dbgen.ListTeamOwnedChainsParams{OrgID: s.orgID, TeamID: owner})
		if err != nil {
			return fmt.Errorf("list the escalation chains of the team %s: %w", before.PublicID, err)
		}
		if len(schedules) > 0 || len(chains) > 0 {
			holders := make([]Holder, 0, len(schedules)+len(chains))
			for _, sc := range schedules {
				holders = append(holders, Holder{Type: HolderSchedule, PublicID: sc.PublicID, Name: sc.Name})
			}
			for _, c := range chains {
				holders = append(holders, Holder{Type: HolderChain, PublicID: c.PublicID, Name: c.Name})
			}
			return &InUseError{Holders: holders}
		}
		now := s.clock.Now().UTC()
		dests, err := q.ReleaseOwnedDestinations(ctx, dbgen.ReleaseOwnedDestinationsParams{OrgID: s.orgID,
			TeamID: owner, Now: now})
		if err != nil {
			return fmt.Errorf("release the destinations of the team %s: %w", before.PublicID, err)
		}
		for _, d := range dests {
			if err := s.released(ctx, q, before, actionDestinationUpdated, resourceDestination, hintDestination,
				d.PublicID, d.Name); err != nil {
				return err
			}
		}
		routes, err := q.ReleaseOwnedRoutes(ctx, dbgen.ReleaseOwnedRoutesParams{OrgID: s.orgID, TeamID: owner,
			Now: now})
		if err != nil {
			return fmt.Errorf("release the routes of the team %s: %w", before.PublicID, err)
		}
		for _, rt := range routes {
			if err := s.released(ctx, q, before, actionRouteUpdated, resourceRoute, hintRoute, rt.PublicID,
				rt.Name); err != nil {
				return err
			}
		}
		// Its Maintenance windows after its Routes and before its membership lock, in the order a change of an Alert
		// Group takes them: grouping holds a Route's row FOR SHARE, the decision whether windows keep the Alert Group
		// back then reads the Team's windows FOR SHARE, and the re-render takes the Team's membership lock shared.
		// Closing them under the membership lock would close a cycle with such a change. One cycle remains: a
		// transaction that changes several Alert Groups (a Snapshot) can take the Team's membership lock for one and
		// then read its windows FOR SHARE in the decision for a later one; PostgreSQL detects that deadlock and Delete
		// runs the deletion again.
		if s.windows != nil {
			if err := s.windows.CloseOnDelete(ctx, q.DB(), s.orgID, before.ID, r.Actor, r.Transport,
				r.Address); err != nil {
				return fmt.Errorf("close the maintenance windows of the team %s: %w", before.PublicID, err)
			}
		}
		// The Team's Destinations go last, after its Destinations, Routes and Maintenance windows: grouping holds a
		// Route's row FOR SHARE before it takes the Team's membership lock shared, so taking the lock before the
		// Routes' rows would close a cycle with it.
		if len(before.DestinationEntries) > 0 {
			if err := s.changeDestinations(ctx, q, before, now, func() ([]int64, error) {
				if err := q.DeleteAllTeamDestinations(ctx, dbgen.DeleteAllTeamDestinationsParams{OrgID: s.orgID,
					TeamID: before.ID}); err != nil {
					return nil, fmt.Errorf("remove the destinations of the team %s: %w", before.PublicID, err)
				}
				return nil, nil
			}); err != nil {
				return err
			}
		}
		if err := q.DeleteTeamUsers(ctx, dbgen.DeleteTeamUsersParams{OrgID: s.orgID, TeamID: before.ID}); err != nil {
			return fmt.Errorf("remove the people of the team %s: %w", before.PublicID, err)
		}
		if err := s.writeMatchers(ctx, q, before.ID, nil); err != nil {
			return err
		}
		if err := s.bumpVersion(ctx, q); err != nil {
			return err
		}
		if err := q.DeleteTeamIdpEntries(ctx, dbgen.DeleteTeamIdpEntriesParams{OrgID: s.orgID,
			TeamID: before.ID}); err != nil {
			return fmt.Errorf("remove the identity provider entries of the team %s: %w", before.PublicID, err)
		}
		if err := q.DeleteTeamMentions(ctx, dbgen.DeleteTeamMentionsParams{OrgID: s.orgID,
			TeamID: before.ID}); err != nil {
			return fmt.Errorf("remove the team mentions of the team %s: %w", before.PublicID, err)
		}
		if err := s.writeChains(ctx, q, before.ID, nil, now); err != nil {
			return err
		}
		if err := q.DeleteTeam(ctx, dbgen.DeleteTeamParams{OrgID: s.orgID, ID: before.ID,
			Now: pgtype.Timestamptz{Time: now, Valid: true}}); err != nil {
			return fmt.Errorf("delete the team %s: %w", before.PublicID, err)
		}
		if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionDeleted, Resource: resourceOf(before),
			Diff: []audit.Change{{Pointer: "/deleted_at", After: now}},
			Details: map[string]any{"users_removed": before.UserCount, "routes_released": len(routes),
				"destinations_released": len(dests)},
			SourceAddress: r.Address}); err != nil {
			return err
		}
		if err := q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: Hint, ID: before.PublicID}); err != nil {
			return err
		}
		// The chains the deleted object named no longer read it among their referrers.
		return s.notifyChains(ctx, q, before.ChainEntries, nil, false)
	})
	return before, err
}

// released records that the deletion of the Team t left a Route or a Destination without an owner: an Audit log entry
// by the system with the change of its owning_team_id, and its live hint.
func (s *Service) released(ctx context.Context, q Queries, t Team, action, resource, hint, publicID,
	name string) error {
	if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: audit.System,
		Transport: audit.TransportSystem, Action: action,
		Resource: audit.Resource{Type: resource, PublicID: publicID, Name: name},
		Diff:     []audit.Change{{Pointer: "/owning_team_id", Before: t.PublicID}},
		Details:  map[string]any{"reason": "team_deleted", "team": t.PublicID}}); err != nil {
		return err
	}
	return q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: hint, ID: publicID})
}

// Users lists the people in the Team publicID, by name.
func (s *Service) Users(ctx context.Context, publicID string) ([]Person, error) {
	t, err := s.get(ctx, s.store, publicID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.ListTeamUsers(ctx, dbgen.ListTeamUsersParams{OrgID: s.orgID, TeamID: t.ID})
	if err != nil {
		return nil, fmt.Errorf("list the people of the team %s: %w", t.PublicID, err)
	}
	out := make([]Person, len(rows))
	for i, r := range rows {
		out[i] = personOf(dbgen.GetTeamUserRow(r))
	}
	if err := s.withLinks(ctx, s.store, out); err != nil {
		return nil, err
	}
	return out, nil
}

func personOf(r dbgen.GetTeamUserRow) Person {
	m := Person{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Login: r.Login, Role: r.Role,
		Sources: sourcesOf(r.ByHand, r.ByIdp), IdpEntries: []IdpEntry{}, Linked: []LinkedMessenger{}}
	if r.ByIdp {
		m.IdpEntries = matchesOf(r.IdpMatches)
	}
	return m
}

// withLinks sets the messengers each person linked.
func (s *Service) withLinks(ctx context.Context, q Queries, list []Person) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]int64, len(list))
	index := make(map[int64]int, len(list))
	for i, m := range list {
		ids[i], index[m.ID] = m.ID, i
	}
	rows, err := q.ListLinkedMessengers(ctx, dbgen.ListLinkedMessengersParams{OrgID: s.orgID, UserIds: ids})
	if err != nil {
		return fmt.Errorf("list the account links of the people: %w", err)
	}
	for _, r := range rows {
		if i, ok := index[r.UserID]; ok {
			list[i].Linked = append(list[i].Linked, LinkedMessenger{Type: r.Type, ConnectionPublicID: r.PublicID,
				ConnectionName: r.Name})
		}
	}
	return nil
}

// unknownUser is the refusal of a User to add who does not exist or is deleted.
func unknownUser() *FieldError {
	return &FieldError{Pointer: "/user_id", Code: CodeUnknownID, Detail: "No such User."}
}

// AddUser adds the User userID to the Team teamID by hand (C-25.FR-3) and reports whether it added them: a User
// already in the Team by hand changes nothing, and one in it through the identity provider gets the source by_hand too.
// A User that does not exist or is deleted is an unknown_id FieldError; a disabled one may be added.
func (s *Service) AddUser(ctx context.Context, r Requester, teamID, userID string) (Person, bool, error) {
	uid, err := publicid.Parse(publicid.User, userID)
	if err != nil {
		return Person{}, false, unknownUser()
	}
	var (
		out   Person
		added bool
	)
	err = s.store.InTx(ctx, func(q Queries) error {
		t, err := s.lock(ctx, q, teamID)
		if err != nil {
			return err
		}
		u, err := q.LockTeamUser(ctx, dbgen.LockTeamUserParams{OrgID: s.orgID, PublicID: uid})
		if errors.Is(err, pgx.ErrNoRows) {
			return unknownUser()
		}
		if err != nil {
			return fmt.Errorf("read the user %s: %w", uid, err)
		}
		var was []string
		if prior, err := q.GetTeamUser(ctx, dbgen.GetTeamUserParams{OrgID: s.orgID, TeamID: t.ID,
			PublicID: uid}); err == nil {
			was = sourcesOf(prior.ByHand, prior.ByIdp)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read %s in the team %s: %w", uid, t.PublicID, err)
		}
		n, err := q.InsertTeamUser(ctx, dbgen.InsertTeamUserParams{OrgID: s.orgID, TeamID: t.ID, UserID: u.ID,
			Now: s.clock.Now().UTC()})
		if err != nil {
			return fmt.Errorf("add %s to the team %s: %w", uid, t.PublicID, err)
		}
		row, err := q.GetTeamUser(ctx, dbgen.GetTeamUserParams{OrgID: s.orgID, TeamID: t.ID, PublicID: uid})
		if err != nil {
			return fmt.Errorf("read %s in the team %s: %w", uid, t.PublicID, err)
		}
		list := []Person{personOf(row)}
		if err := s.withLinks(ctx, q, list); err != nil {
			return err
		}
		out, added = list[0], n > 0
		if !added {
			return nil
		}
		change := audit.Change{Pointer: "/users/" + u.PublicID, After: personView{Sources: out.Sources}}
		if len(was) > 0 {
			change.Before = personView{Sources: was}
		}
		if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionUserAdded, Resource: resourceOf(t), Diff: []audit.Change{change},
			Details: map[string]any{"user": u.PublicID, "user_name": u.Name}, SourceAddress: r.Address}); err != nil {
			return err
		}
		return q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: Hint, ID: t.PublicID})
	})
	if err != nil {
		return Person{}, false, err
	}
	return out, added, nil
}

// personView is a person in a Team as the Audit log diff shows them.
type personView struct {
	Sources []string `json:"sources"`
}

// RemoveUser takes away the source by_hand of the User userID in the Team teamID (C-25.FR-3, FR-4): a person also in
// it through the identity provider stays in it with the source idp, any other leaves it. A User with no source by_hand
// in the Team, such as one in it only through the identity provider, is ErrNotInTeam. The row is read locked, so that
// a sign-in that changes the same row meanwhile is waited for and its outcome decides.
func (s *Service) RemoveUser(ctx context.Context, r Requester, teamID, userID string) error {
	uid, err := publicid.Parse(publicid.User, userID)
	if err != nil {
		return ErrNotInTeam
	}
	return s.store.InTx(ctx, func(q Queries) error {
		t, err := s.lock(ctx, q, teamID)
		if err != nil {
			return err
		}
		locked, err := q.LockTeamMember(ctx, dbgen.LockTeamMemberParams{OrgID: s.orgID, TeamID: t.ID, PublicID: uid})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !locked.ByHand {
			return ErrNotInTeam
		}
		if err != nil {
			return fmt.Errorf("lock %s in the team %s: %w", uid, t.PublicID, err)
		}
		row := dbgen.GetTeamUserRow(locked)
		change := audit.Change{Pointer: "/users/" + row.PublicID, Before: personView{Sources: personOf(row).Sources}}
		var n int64
		if row.ByIdp {
			n, err = q.ClearByHand(ctx, dbgen.ClearByHandParams{OrgID: s.orgID, TeamID: t.ID, UserID: row.ID})
			change.After = personView{Sources: sourcesOf(false, true)}
		} else {
			n, err = q.DeleteTeamUser(ctx, dbgen.DeleteTeamUserParams{OrgID: s.orgID, TeamID: t.ID, UserID: row.ID})
		}
		if err != nil {
			return fmt.Errorf("take the source by_hand of %s in the team %s: %w", uid, t.PublicID, err)
		}
		if n != 1 { // the row is locked, so it is as read
			return fmt.Errorf("take the source by_hand of %s in the team %s: %d rows changed", uid, t.PublicID, n)
		}
		if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionUserRemoved, Resource: resourceOf(t), Diff: []audit.Change{change},
			Details: map[string]any{"user": row.PublicID, "user_name": row.Name}, SourceAddress: r.Address}); err != nil {
			return err
		}
		return q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: Hint, ID: t.PublicID})
	})
}

// RemoveUserTeams takes the deleted User userID out of every Team (C-03.FR-13 revised, C-25.FR-3), in the transaction
// tx of the deletion, each recorded as team.user_removed by the actor of the deletion, with the User — named as the
// deletion left them — and the reason user_deleted.
// It is the users package's TeamRemover; it has nothing to run once tx committed.
func (s *Service) RemoveUserTeams(ctx context.Context, tx usersdb.DBTX, userID int64, actor audit.Actor,
	t audit.Transport, addr netip.Addr) (func(context.Context), error) {
	q := s.store.On(tx)
	rows, err := q.DeleteUserTeams(ctx, dbgen.DeleteUserTeamsParams{OrgID: s.orgID, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("remove the user %d from their teams: %w", userID, err)
	}
	for _, r := range rows {
		m := personOf(dbgen.GetTeamUserRow{ByHand: r.ByHand, ByIdp: r.ByIdp})
		if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: actor, Transport: t,
			Action: ActionUserRemoved, Resource: audit.Resource{Type: ResourceTeam, PublicID: r.PublicID, Name: r.Name},
			Diff:          []audit.Change{{Pointer: "/users/" + r.UserPublicID, Before: personView{Sources: m.Sources}}},
			Details:       map[string]any{"user": r.UserPublicID, "user_name": r.UserName, "reason": "user_deleted"},
			SourceAddress: addr}); err != nil {
			return nil, err
		}
		if err := q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: Hint, ID: r.PublicID}); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// taken maps the refusal of the unique index of the names or of the slugs to ErrNameTaken or ErrSlugTaken.
func taken(err error) error {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == uniqueViolation {
		switch pgErr.ConstraintName {
		case nameKey:
			return ErrNameTaken
		case slugKey:
			return ErrSlugTaken
		}
	}
	return err
}

// resourceOf is a Team as the Audit log names it.
func resourceOf(t Team) audit.Resource {
	return audit.Resource{Type: ResourceTeam, PublicID: t.PublicID, Name: t.Name}
}

// view is a Team as its Audit log diff shows it: its own Working hours, null when it follows the Organization's, its
// identity provider entries, the Destinations of the Team with their Severity conditions and its Team mentions.
type view struct {
	Name            string        `json:"name"`
	Slug            string        `json:"slug"`
	Description     string        `json:"description"`
	OwnWorkingHours bool          `json:"own_working_hours"`
	WorkingHours    *WorkingHours `json:"working_hours"`
	Matchers        []Matcher     `json:"matchers"`
	IdpEntries      []IdpEntry    `json:"idp_entries"`
	// DestinationEntries are the Destinations of the Team (C-26.FR-1).
	DestinationEntries []DestinationEntry `json:"destination_entries"`
	// TeamMentions are the Team mentions of the Team (C-25.FR-8, FR-11).
	TeamMentions []MentionInput `json:"team_mentions"`
	// ChainEntries are the Escalation chains of the Team (C-32.FR-2).
	ChainEntries []ChainEntry `json:"chain_entries"`
	// ManagedBy is the mark of the tool that keeps the Team as code (C-33.FR-11).
	ManagedBy *string `json:"managed_by"`
}

func viewOf(t Team) view {
	ms := t.Matchers
	if ms == nil {
		ms = []Matcher{}
	}
	dests := t.DestinationEntries
	if dests == nil {
		dests = []DestinationEntry{}
	}
	chains := t.ChainEntries
	if chains == nil {
		chains = []ChainEntry{}
	}
	return view{Name: t.Name, Slug: t.Slug, Description: t.Description, OwnWorkingHours: t.Own != nil,
		WorkingHours: t.Own, Matchers: ms, IdpEntries: nonNilEntries(t.IdpEntries), DestinationEntries: dests,
		TeamMentions: mentionInputs(t.Mentions), ChainEntries: chains, ManagedBy: t.ManagedBy}
}

// exportInfo sets the muster_team_info series of a Team.
func (s *Service) exportInfo(publicID, name string) {
	s.infoMu.Lock()
	defer s.infoMu.Unlock()
	if old, ok := s.info[publicID]; ok && old != name {
		metrics.TeamInfo.Delete(publicID, old)
	}
	s.info[publicID] = name
	metrics.TeamInfo.With(publicID, name).Set(1)
}

// unexportInfo removes the muster_team_info series of a Team.
func (s *Service) unexportInfo(publicID string) {
	s.infoMu.Lock()
	defer s.infoMu.Unlock()
	if old, ok := s.info[publicID]; ok {
		metrics.TeamInfo.Delete(publicID, old)
		delete(s.info, publicID)
	}
}

// RefreshInfo makes muster_team_info list exactly the Teams that are not deleted, as the database has them, whichever
// replica changed them (C-25.FR-11).
func (s *Service) RefreshInfo(ctx context.Context) error {
	// The read happens under the lock, so that a local change exported meanwhile is never undone by an older read.
	s.infoMu.Lock()
	defer s.infoMu.Unlock()
	rows, err := s.store.ListTeamInfo(ctx, s.orgID)
	if err != nil {
		return fmt.Errorf("list the teams for their info metric: %w", err)
	}
	want := make(map[string]string, len(rows))
	for _, r := range rows {
		want[r.PublicID] = r.Name
	}
	for id, name := range s.info {
		if want[id] != name {
			metrics.TeamInfo.Delete(id, name)
			delete(s.info, id)
		}
	}
	for id, name := range want {
		s.info[id] = name
		metrics.TeamInfo.With(id, name).Set(1)
	}
	return nil
}

// InfoChanged asks RunInfo to refresh muster_team_info: a hint said a Team changed, maybe on another replica. It
// never blocks.
func (s *Service) InfoChanged() {
	select {
	case s.infoChanged <- struct{}{}:
	default:
	}
}

// RunInfo keeps muster_team_info current until ctx ends: it refreshes it at once, after InfoChanged and at every tick,
// which also repairs a refresh that failed.
func (s *Service) RunInfo(ctx context.Context, ticks <-chan time.Time) {
	for {
		_ = s.RefreshInfo(ctx) // a failed refresh is repeated at the next tick
		select {
		case <-ctx.Done():
			return
		case <-s.infoChanged:
		case <-ticks:
		}
	}
}
