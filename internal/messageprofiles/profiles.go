// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package messageprofiles keeps the Message profiles of an Organization (C-44).
package messageprofiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/templates"
)

const (
	// ResourceType is the Audit log resource of a Message profile.
	ResourceType = "message_profile"
	// Compact and Detailed are the immutable system keys, independent of public IDs.
	Compact       = "compact"
	Detailed      = "detailed"
	formatVersion = 1
)

// ErrNotFound covers a wrong resource type and a profile outside this Organization alike.
var ErrNotFound = errors.New("no such Message profile")

// StatusStyle and Styles are the same settings returned by the Organization.
type StatusStyle = organization.StatusStyle
type Styles = organization.MessageStatusStyles

func defaultStyles() Styles {
	return Styles{
		Firing:       StatusStyle{Emoji: "🔴", Color: "#d32f2f"},
		Acknowledged: StatusStyle{Emoji: "🟠", Color: "#f57c00"},
		Snoozed:      StatusStyle{Emoji: "⚪", Color: "#9e9e9e"},
		Resolved:     StatusStyle{Emoji: "🟢", Color: "#388e3c"},
		Storm:        StatusStyle{Emoji: "⛈", Color: "#6a1b9a"},
	}
}

// Block identifies an occurrence independently of its kind and position.
type Block struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Settings map[string]any `json:"settings"`
}

// Document is the ordered presentation. With no channel or Thread overrides all
// channels use these blocks and Thread replies inherit the root Alert style.
type Document struct {
	Blocks           []Block             `json:"blocks"`
	Thread           map[string]any      `json:"thread,omitempty"`
	ProfileChannels  map[string]Override `json:"profile_channels,omitempty"`
	AckTimeoutNotice *string             `json:"ack_timeout_notice,omitempty"`
}

// Summary is the catalogue entry. A nonempty SystemKey identifies a built-in.
type Summary struct {
	PublicID, Name, SystemKey string
	OwningTeamID, ManagedBy   string
	CreatedAt                 time.Time
	Version                   int64
}

// Profile keeps the content revision separate from the version used for If-Match.
type Profile struct {
	Summary
	FormatVersion, ContentRevision int64
	Document                       Document
}

// Page includes just the Organization settings a profile reader may see.
type Page struct {
	Items           []Summary
	Next            int64
	DefaultID       string
	Styles          Styles
	LabelExclusions []string
}

// Queries are the scoped reads and the writes of a single transaction.
type Queries interface {
	ProfilesReady(context.Context, int64) (bool, error)
	ReadProfileUpgrade(context.Context, dbgen.ReadProfileUpgradeParams) (dbgen.ReadProfileUpgradeRow, error)
	impactQueries
	audit.Store
	DependentRouteOverrides(context.Context, dbgen.DependentRouteOverridesParams) ([][]byte, error)
	LockProfileTeam(context.Context, dbgen.LockProfileTeamParams) (int64, error)
	LockProfileRules(context.Context, dbgen.LockProfileRulesParams) ([]string, error)
	InsertProfile(context.Context, dbgen.InsertProfileParams) error
	UpdateProfile(context.Context, dbgen.UpdateProfileParams) (int64, error)
	LockOrganization(context.Context, int64) (int64, error)
	EnsureBuiltin(context.Context, dbgen.EnsureBuiltinParams) error
	EnsureSettings(context.Context, dbgen.EnsureSettingsParams) error
	ListProfiles(context.Context, dbgen.ListProfilesParams) ([]dbgen.ListProfilesRow, error)
	GetProfile(context.Context, dbgen.GetProfileParams) (dbgen.GetProfileRow, error)
}

// Store runs startup or a profile write in a single transaction for its Organization.
type Store interface {
	Queries
	InTx(context.Context, func(Queries) error) error
}

type pgQueries struct {
	exec dbgen.DBTX
	*dbgen.Queries
	audit.Store
}

func queriesFor(db dbgen.DBTX) pgQueries {
	return pgQueries{db, dbgen.New(db), audit.NewStore(db)}
}

func (q pgQueries) Notify(ctx context.Context, h db.Hint) error {
	return db.NotifyHint(ctx, q.exec, h)
}

type pgStore struct {
	pgQueries
	pool *pgxpool.Pool
}

// NewStore serves a catalogue over the main pool.
func NewStore(pool *pgxpool.Pool) Store {
	return pgStore{queriesFor(pool), pool}
}

func (s pgStore) InTx(ctx context.Context, f func(Queries) error) error {
	return db.Write(ctx, s.pool, func(tx pgx.Tx) error { return f(queriesFor(tx)) })
}

// Ensure creates only missing built-ins and settings. Locking the Organization first
// also serializes concurrent initialization when called outside the migration lock.
func Ensure(ctx context.Context, store Store, orgID int64, now time.Time) error {
	return store.InTx(ctx, func(q Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return fmt.Errorf("lock the Organization for Message profiles: %w", err)
		}
		for _, preset := range []struct{ key, name string }{{Compact, "Compact"}, {Detailed, "Detailed"}} {
			data, err := json.Marshal(builtin(preset.key))
			if err != nil {
				return fmt.Errorf("encode %s: %w", preset.name, err)
			}
			if err := q.EnsureBuiltin(ctx, dbgen.EnsureBuiltinParams{
				OrgID: orgID, PublicID: publicid.New(publicid.MessageProfile), SystemKey: preset.key,
				Name: preset.name, FormatVersion: formatVersion, Document: data, CreatedAt: now.UTC(),
			}); err != nil {
				return fmt.Errorf("ensure %s: %w", preset.name, err)
			}
		}
		styles, _ := json.Marshal(defaultStyles()) // a struct of strings
		if err := q.EnsureSettings(ctx, dbgen.EnsureSettingsParams{OrgID: orgID, Styles: styles}); err != nil {
			return fmt.Errorf("ensure the Organization's presentation defaults: %w", err)
		}
		return nil
	})
}

// builtin builds a complete preset with fresh block IDs. The database keeps the
// first document, including those IDs, across every subsequent startup.
func builtin(key string) Document {
	d := preset(key)
	for i := range d.Blocks {
		d.Blocks[i].ID = publicid.New(publicid.MessageBlock)
	}
	return d
}

// Keep the preset's settings independent of each Organization's block IDs.
func preset(key string) Document {
	var d Document
	add := func(kind string, settings map[string]any) {
		d.Blocks = append(d.Blocks, Block{Kind: kind, Settings: settings})
	}
	add("heading", map[string]any{"show_number": true, "show_title": true})
	add("summary", map[string]any{"source": "summary", "differences": "first", "bold": true})
	description := "first"
	fields := []string{"started_at"}
	if key == Detailed {
		description = "per_alert"
		fields = append(fields, "resolved_at", "duration")
	}
	add("description", map[string]any{"source": "description", "differences": description, "bold": false})
	add("information", map[string]any{"fields": fields})
	if key == Detailed {
		for _, source := range []string{"group", "common"} {
			add("labels", map[string]any{"source": source, "format": "lines", "bold_names": true,
				"distinct_values": "unique", "distinct_limit": 5})
		}
	} else {
		add("labels", map[string]any{"source": "route", "format": "inline", "distinct_values": "count"})
	}
	add("annotations", map[string]any{"enabled": false, "differences": "per_alert"})
	alerts := map[string]any{"single": "instance", "show_resolved": true, "resolved_order": "latest",
		"resolved_style": "strike"}
	if key == Detailed {
		alerts["format"], alerts["labels"], alerts["order"], alerts["limit"] = "d", "all_differences", "newest", 10
	} else {
		alerts["format"], alerts["labels"], alerts["order"], alerts["limit"] = "a", "distinguishing", "identifier", 5
	}
	add("alerts", alerts)
	add("links", map[string]any{"rules": "all", "placement": "beside_alert"})
	add("service", map[string]any{"enabled": true})
	add("buttons", map[string]any{"enabled": true})
	return d
}

// Service is bound to the Organization of the authenticated API.
type Service struct {
	orgID    int64
	store    Store
	audit    *audit.Writer
	business clock.Clock
	sandbox  *templates.Sandbox
	keys     *keyring.Keyring
}

// New returns the Message profile service for orgID.
func New(orgID int64, store Store) *Service {
	return &Service{orgID: orgID, store: store}
}

// WithWrites supplies the transaction's Audit log, business clock and ADR-0012 sandbox.
func (s *Service) WithWrites(w *audit.Writer, business clock.Clock, sandbox *templates.Sandbox) *Service {
	s.audit, s.business, s.sandbox = w, business, sandbox
	return s
}

// List reads a page after the internal ID in the cursor, in creation order.
func (s *Service) List(ctx context.Context, after int64, limit int) (Page, error) {
	limit = min(max(limit, 1), 500)
	rows, err := s.store.ListProfiles(ctx, dbgen.ListProfilesParams{
		OrgID: s.orgID, AfterID: after, PageSize: int32(limit) + 1,
	})
	if err != nil {
		return Page{}, fmt.Errorf("list Message profiles: %w", err)
	}
	if len(rows) == 0 {
		return Page{}, errors.New("the Organization has no default Message profile")
	}
	first := rows[0]
	page := Page{DefaultID: first.DefaultPublicID, LabelExclusions: first.MessageLabelExclusions}
	if err := json.Unmarshal(first.MessageStatusStyles, &page.Styles); err != nil {
		return Page{}, fmt.Errorf("read the Message profile status styles: %w", err)
	}
	for i, row := range rows {
		if !row.ID.Valid {
			break // settings only, after the last profile
		}
		if i == limit {
			page.Next = rows[i-1].ID.Int64
			break
		}
		page.Items = append(page.Items, Summary{
			PublicID: row.PublicID.String, Name: row.Name.String, SystemKey: row.SystemKey.String,
			OwningTeamID: row.TeamPublicID.String, ManagedBy: row.ManagedBy.String,
			CreatedAt: row.CreatedAt.Time.UTC(), Version: row.Version.Int64,
		})
	}
	return page, nil
}

// Get reads the saved document without resolving any references outside it.
func (s *Service) Get(ctx context.Context, id string) (Profile, error) {
	return s.get(ctx, s.store, id)
}

func (s *Service) get(ctx context.Context, q Queries, id string) (Profile, error) {
	id, err := publicid.Parse(publicid.MessageProfile, id)
	if err != nil {
		return Profile{}, ErrNotFound
	}
	row, err := q.GetProfile(ctx, dbgen.GetProfileParams{OrgID: s.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, fmt.Errorf("read the Message profile: %w", err)
	}
	if row.FormatVersion != formatVersion {
		return Profile{}, errors.New("unknown Message profile format")
	}
	p := Profile{
		Summary: Summary{PublicID: row.PublicID, Name: row.Name, SystemKey: row.SystemKey.String,
			OwningTeamID: row.TeamPublicID.String, ManagedBy: row.ManagedBy.String,
			CreatedAt: row.CreatedAt.UTC(), Version: row.Version},
		FormatVersion: row.FormatVersion, ContentRevision: row.ContentRevision,
	}
	if err := json.Unmarshal(row.Document, &p.Document); err != nil {
		return Profile{}, fmt.Errorf("read the Message profile document: %w", err)
	}
	return p, nil
}
