// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/organization"
)

// chainCall is one call of the runs of the chains: Start or Stop, with the start of the chains it ran in.
type chainCall struct {
	op    string
	group int64
	gen   int64
	start ChainStart
	stop  ChainStop
}

// fakeChains are the runs of the chains in memory: each Start starts n runs, none when n is 0, in the current start of
// its Alert Group, which Started then reports; RanOut answers ranOut.
type fakeChains struct {
	calls   []chainCall
	n       int
	started map[[2]int64]bool
	ranOut  bool
	err     error
}

func (f *fakeChains) Start(_ context.Context, _ DBTX, g *Group, s ChainStart) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.calls = append(f.calls, chainCall{op: "start", group: g.ID, gen: g.ChainGeneration, start: s})
	if f.n > 0 {
		f.started[[2]int64{g.ID, g.ChainGeneration}] = true
	}
	if s.After != nil {
		s.After(func(context.Context) {})
	}
	return f.n, nil
}

func (f *fakeChains) Stop(_ context.Context, _ DBTX, g *Group, s ChainStop) error {
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, chainCall{op: "stop", group: g.ID, gen: g.ChainGeneration, stop: s})
	return nil
}

func (f *fakeChains) Started(_ context.Context, _ DBTX, g *Group) (bool, error) {
	return f.started[[2]int64{g.ID, g.ChainGeneration}], f.err
}

func (f *fakeChains) RanOut(context.Context, DBTX, *Group) (bool, error) {
	return f.ranOut, f.err
}

// withChains gives the harness the runs of the chains, each start starting one run.
func (h *harness) withChains() *fakeChains {
	f := &fakeChains{n: 1, started: map[[2]int64]bool{}}
	h.svc.SetChainRuns(f)
	return f
}

// since are the calls made from index from on, as "op gen" strings with what they started or stopped.
func (f *fakeChains) since(from int) []string {
	return f.sinceOf(from, 0)
}

// sinceOf are the calls of since made for the Alert Group group, every Alert Group's for 0.
func (f *fakeChains) sinceOf(from int, group int64) []string {
	var out []string
	for _, c := range f.calls[from:] {
		if group != 0 && c.group != group {
			continue
		}
		switch {
		case c.op == "stop":
			out = append(out, "stop "+c.stop.Command)
		case c.start.All:
			out = append(out, "start all")
		default:
			s := "start"
			if c.start.Rise {
				s += " rise from " + string(c.start.Before)
			}
			if len(c.start.Teams) > 0 {
				s += " teams"
			}
			out = append(out, s)
		}
	}
	return out
}

// windowStarts runs the start of the Maintenance window 71 of the Route db, which keeps back every open Alert Group of
// the Route, as the batches of its keep_back row do (maintenance.go); windowEnds runs its end, which keeps none back
// any more.
func (h *harness) windowStarts(t *testing.T) {
	t.Helper()
	h.svc.SetKeepBack(&fakeKeep{decide: func(g *Group) Decision {
		return Decision{KeptBack: g.RouteID == 2, Windows: []int64{71}}
	}})
	h.windowMoment(t, KindMaintenanceWindowKeepBack, "", MaintenanceWindow{Active: true})
}

func (h *harness) windowEnds(t *testing.T) {
	t.Helper()
	h.svc.SetKeepBack(&fakeKeep{})
	h.windowMoment(t, KindMaintenanceWindowRelease, CauseWindowEnded, MaintenanceWindow{Released: true})
}

// windowMoment runs the work row kind of the window 71 on the Route db, in the state w, with the cause of a release.
func (h *harness) windowMoment(t *testing.T, kind string, cause MaintenanceCause, w MaintenanceWindow) {
	t.Helper()
	w.ID, w.PublicID, w.ObjectType, w.ObjectID, w.ObjectPublicID = 71, windowPublicID(71), WindowOfRoute, 2,
		"RTDBAAAAAAAAAA"
	h.db.updates = append(h.db.updates, &fakeUpdate{id: h.db.id(), kind: kind, windowID: 71, cause: string(cause),
		requested: h.clock.Now()})
	worker := &UpdateWorker{Service: h.svc, Log: h.svc.log, Windows: &fakeWindows{windows: map[int64]MaintenanceWindow{
		71: w}}, Lease: db.Lease{Owner: "replica-a", Duration: UpdateLease,
		Clocks: clock.Clocks{Business: h.clock, Real: clock.NewManual(t0.Add(-24 * time.Hour))}}}
	if _, err := worker.Round(t.Context()); err != nil {
		t.Fatalf("the window's %s: %v", kind, err)
	}
}

// TestChainPoints is C-32.FR-5, C-32.AC-3, C-09.FR-9, C-11.FR-6, C-10.FR-1, C-34.FR-7, FR-14, FR-15, FR-18 and FR-19:
// every point of the table of C-32.FR-5 starts, starts over or stops the chains as its row says, opening a new start
// of the chains (chain_generation) only where they start or start over; a Maintenance window that keeps the Alert Group
// back stops them as at a start-over, and its end starts them over only while it is firing and nobody owns it, at its
// first Publication for one never published, at once for one that no Destination can publish; the rows of an
// attachment are attachmentPoints. Only the calls for the Alert Group of the row are compared.
func TestChainPoints(t *testing.T) {
	published := func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		g := h.firing(t, "x")
		h.publish(t, g, t0)
		return g
	}
	cases := []struct {
		name string
		// run makes the change after the setup and returns the Alert Group; the calls it expects follow.
		run  func(t *testing.T, h *harness) *dbgen.LockGroupsRow
		want []string
		gen  int64
	}{
		{"the first publication starts them", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return published(t, h)
		}, []string{"start all"}, 1},
		{"a quiet publication by a change of configuration starts none",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := h.firing(t, "x")
				if err := h.svc.MarkPublished(t.Context(), g.ID, t0, false); err != nil {
					t.Fatal(err)
				}
				return g
			}, nil, 0},
		{"a creation that no destination reaches starts them at once",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
					if r.Unreached != nil {
						r.Unreached()
					}
					return nil
				})
				g := h.firing(t, "x")
				// Its first Publication, when a Destination recovers, starts nothing more.
				h.publish(t, g, t0.Add(time.Minute))
				return g
			}, []string{"start all"}, 1},
		{"a creation that a destination reaches waits for its publication",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.svc.SetRerender(func(context.Context, DBTX, Rendering) error { return nil })
				return h.firing(t, "x")
			}, nil, 0},
		{"unacknowledge starts them over", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			g := published(t, h)
			h.people()
			if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
				t.Fatal(err)
			}
			if _, err := h.do(alice, CommandUnacknowledge, g); err != nil {
				t.Fatal(err)
			}
			return g
		}, []string{"start all", "stop acknowledge", "start all"}, 2},
		{"snooze stops them and unsnooze starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.people()
				if _, err := h.do(alice, CommandSnooze, g); err != nil {
					t.Fatal(err)
				}
				if _, err := h.do(alice, CommandUnsnooze, g); err != nil {
					t.Fatal(err)
				}
				return g
			}, []string{"start all", "stop snooze", "start all"}, 2},
		{"the end of a snooze starts them over", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			g := published(t, h)
			h.people()
			if _, err := h.do(alice, CommandSnooze, g); err != nil {
				t.Fatal(err)
			}
			h.clock.Advance(time.Hour)
			h.fire(t, g, TimerSnoozeEnd)
			return g
		}, []string{"start all", "stop snooze", "start all"}, 2},
		{"resolve stops them and unresolve starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.people()
				if _, err := h.do(alice, CommandResolve, g); err != nil {
					t.Fatal(err)
				}
				if _, err := h.do(alice, CommandUnresolve, g); err != nil {
					t.Fatal(err)
				}
				return g
			}, []string{"start all", "stop resolve", "start all"}, 2},
		{"a reopen into firing starts them over", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.reopen(t, func(g *dbgen.LockGroupsRow) { h.publish(t, g, t0) })
		}, []string{"start all", "stop resolve", "start all"}, 2},
		{"a rise to critical that ends an acknowledgement starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				return h.rise(t, func(g *dbgen.LockGroupsRow) {
					h.publish(t, g, t0)
					h.people()
					if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
						t.Fatal(err)
					}
				})
			}, []string{"start all", "stop acknowledge", "start all"}, 2},
		{"a rise of a firing alert group starts only the newly met",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				return h.rise(t, func(g *dbgen.LockGroupsRow) { h.publish(t, g, t0) })
			}, []string{"start all", "start rise from warning"}, 1},
		{"the release of a disabled owner starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.people()
				if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
					t.Fatal(err)
				}
				after, err := h.svc.ReleaseOwner(t.Context(), nil, owner, ReasonOwnerDisabled)
				if err != nil {
					t.Fatal(err)
				}
				after(t.Context())
				return g
			}, []string{"start all", "stop acknowledge", "start all"}, 2},
		{"the own publication of an alert group a storm summary stood for starts them",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				// A Storm holds the creation: delivery reports a Destination, so nothing starts until the end of the
				// Storm publishes the Alert Group, which delivery marks as starting the chains (TestStorm).
				h.svc.SetRerender(func(context.Context, DBTX, Rendering) error { return nil })
				g := h.firing(t, "x")
				h.clock.Advance(30 * time.Minute)
				h.publish(t, g, h.clock.Now())
				return g
			}, []string{"start all"}, 1},
		{"a delivered created event in events mode starts them",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				// The worker marks the delivered created event as a first Publication that starts the chains
				// (TestWebhookEventsMarkPublished).
				g := h.firing(t, "x")
				if err := h.svc.MarkPublished(t.Context(), g.ID, t0.Add(time.Second), true); err != nil {
					t.Fatal(err)
				}
				return g
			}, []string{"start all"}, 1},
		{"an auto-unacknowledge starts them over", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.people()
			h.paging()
			h.db.routes[2].timers.AutoUnacknowledge = true
			var asked []int64
			h.svc.SetReminderReached(reachedAll(&asked))
			g := h.acknowledgedBy(t, bob, "x")
			h.runUntil(t, g, t0.Add(28*time.Hour))
			if g.Status != "firing" || h.events(g)[len(h.events(g))-1] != string(EventAutoUnacknowledged) {
				t.Fatalf("not auto-unacknowledged: %s %v", g.Status, h.events(g))
			}
			return g
		}, []string{"start all", "stop acknowledge", "start all"}, 2},
		{"the release of a deleted owner starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.people()
				if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
					t.Fatal(err)
				}
				after, err := h.svc.ReleaseOwner(t.Context(), nil, owner, ReasonOwnerDeleted)
				if err != nil {
					t.Fatal(err)
				}
				after(t.Context())
				return g
			}, []string{"start all", "stop acknowledge", "start all"}, 2},
		{"a rise to critical that ends a snooze starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := h.rise(t, func(g *dbgen.LockGroupsRow) {
					h.publish(t, g, t0)
					h.people()
					if _, err := h.do(alice, CommandSnooze, g); err != nil {
						t.Fatal(err)
					}
				})
				if g.Status != "firing" {
					t.Fatalf("still %s", g.Status)
				}
				return g
			}, []string{"start all", "stop snooze", "start all"}, 2},
		{"a rise after a quiet publication opens the first start with the newly met chains",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				return h.rise(t, func(g *dbgen.LockGroupsRow) {
					if err := h.svc.MarkPublished(t.Context(), g.ID, t0, false); err != nil {
						t.Fatal(err)
					}
				})
			}, []string{"start rise from warning"}, 1},
		{"a team joining after a quiet publication opens the first start with its chains",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.withTeams()
				a := h.teamAlert("x", "", byLabel(payments))
				h.changes(t, ingest.ChangeFired, a)
				g := h.groupOf(t, a)
				if err := h.svc.MarkPublished(t.Context(), g.ID, t0, false); err != nil {
					t.Fatal(err)
				}
				h.clock.Advance(time.Minute)
				h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
				return g
			}, []string{"start teams"}, 1},
		{"a resolve by the alerts stops them", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			g := published(t, h)
			h.resolve(t, 1)
			return g
		}, []string{"start all", "stop resolve"}, 1},
		{"a team joining starts its chains", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.withTeams()
			a := h.teamAlert("x", "", byLabel(payments))
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.publish(t, g, t0)
			h.clock.Advance(time.Minute)
			h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
			return g
		}, []string{"start all", "start teams"}, 1},
		{"a team joining before the publication starts nothing",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.withTeams()
				a := h.teamAlert("x", "", byLabel(payments))
				h.changes(t, ingest.ChangeFired, a)
				h.clock.Advance(time.Minute)
				h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
				return h.groupOf(t, a)
			}, nil, 0},
		{"new alerts without a rise or a team start nothing",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				return h.join(t, func(g *dbgen.LockGroupsRow) { h.publish(t, g, t0) })
			}, []string{"start all"}, 1},
		{"a fall of the severity level stops none", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			g := h.rise(t, func(g *dbgen.LockGroupsRow) { h.publish(t, g, t0) })
			h.clock.Advance(time.Minute)
			h.resolve(t, 2)
			return g
		}, []string{"start all", "start rise from warning"}, 1},
		// The rows of a Maintenance window (C-34.FR-7, FR-14, FR-15, FR-18, FR-19).
		{"a maintenance window that keeps it back stops them as at a start-over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.windowStarts(t)
				return g
			}, []string{"start all", "stop started_over"}, 1},
		{"the end of the window while firing and nobody owns it starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.windowStarts(t)
				h.clock.Advance(time.Hour)
				h.windowEnds(t)
				return g
			}, []string{"start all", "stop started_over", "start all"}, 2},
		{"the end of the window while acknowledged starts none",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.windowStarts(t)
				h.people()
				if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
					t.Fatal(err)
				}
				h.windowEnds(t)
				return g
			}, []string{"start all", "stop started_over"}, 1},
		{"the end of the window while snoozed starts none",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.windowStarts(t)
				h.people()
				if _, err := h.do(alice, CommandSnooze, g); err != nil {
					t.Fatal(err)
				}
				h.windowEnds(t)
				return g
			}, []string{"start all", "stop started_over"}, 1},
		{"a point of starting over while kept back starts none, the end of the window does",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.windowStarts(t)
				h.people()
				if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
					t.Fatal(err)
				}
				if _, err := h.do(alice, CommandUnacknowledge, g); err != nil {
					t.Fatal(err)
				}
				h.windowEnds(t)
				return g
			}, []string{"start all", "stop started_over", "start all"}, 2},
		{"a creation kept back starts them at its first publication after the window",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.svc.SetKeepBack(&fakeKeep{decide: keptBy(71)})
				h.svc.SetRerender(func(context.Context, DBTX, Rendering) error { return nil })
				g := h.firing(t, "x")
				h.windowEnds(t)
				if g.ChainGeneration != 0 {
					t.Fatal("started at the end of the window before its publication")
				}
				h.publish(t, g, h.clock.Now())
				return g
			}, []string{"start all"}, 1},
		{"a publication while kept back starts none, the end of the window starts them",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.svc.SetKeepBack(&fakeKeep{decide: keptBy(71)})
				g := h.firing(t, "x")
				h.publish(t, g, t0)
				if g.ChainGeneration != 0 {
					t.Fatal("started by a publication while kept back")
				}
				h.windowEnds(t)
				return g
			}, []string{"start all"}, 1},
		{"a creation kept back that no destination reaches starts them at the end of the window",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.svc.SetKeepBack(&fakeKeep{decide: keptBy(71)})
				h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
					if r.Unreached != nil {
						r.Unreached()
					}
					return nil
				})
				g := h.firing(t, "x")
				if g.ChainGeneration != 0 {
					t.Fatal("started at its creation while kept back")
				}
				h.windowEnds(t)
				return g
			}, []string{"start all"}, 1},
		{"a creation that no destination reaches keeps its chains stopped while kept back",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
					if r.Unreached != nil {
						r.Unreached()
					}
					return nil
				})
				g := h.firing(t, "x")
				h.windowStarts(t)
				h.windowEnds(t)
				return g
			}, []string{"start all", "stop started_over", "start all"}, 2},
		{"a team joining stops none", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.withTeams()
			a := h.teamAlert("x", "", byLabel(payments))
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.publish(t, g, t0)
			// The joining Team is in a window: it never makes the Alert Group kept back (C-34.FR-7, FR-8).
			h.svc.SetKeepBack(&fakeKeep{decide: keptBy(71)})
			h.clock.Advance(time.Minute)
			h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
			return g
		}, []string{"start all", "start teams"}, 1},
		{"a team joining that ends keeping it back starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				h.withTeams()
				a := h.teamAlert("x", "", byLabel(payments))
				h.changes(t, ingest.ChangeFired, a)
				g := h.groupOf(t, a)
				h.publish(t, g, t0)
				h.windowStarts(t)
				h.svc.SetKeepBack(&fakeKeep{decide: func(*Group) Decision {
					return Decision{UncoveredTeams: []int64{search}}
				}})
				h.clock.Advance(time.Minute)
				h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
				if g.KeptBack {
					t.Fatal("still kept back")
				}
				return g
			}, []string{"start all", "stop started_over", "start all"}, 2},
		// Unlike a held Alert Group that a raised Minimum severity releases, which starts no chain, one that a window
		// letting Urgent Alert Groups through no longer keeps back once the raised Minimum severity makes it Urgent
		// starts them over as at any other end of being kept back (C-34.AC-12, FR-13, FR-19).
		{"a raised minimum severity that ends keeping it back starts them over",
			func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
				g := published(t, h)
				h.windowStarts(t)
				h.svc.SetKeepBack(&fakeKeep{decide: func(g *Group) Decision {
					if g.Urgent {
						return Decision{UrgentPass: true}
					}
					return Decision{KeptBack: true, Windows: []int64{71}}
				}})
				h.clock.Advance(time.Minute)
				u := &updates{harness: h, real: clock.NewManual(t0.Add(-24 * time.Hour))}
				u.request("critical")
				u.round(t, u.workerOf("replica-a"))
				if g.KeptBack || g.SeverityLevel != "critical" {
					t.Fatalf("kept back %v at %s", g.KeptBack, g.SeverityLevel)
				}
				return g
			}, []string{"start all", "stop started_over", "start all"}, 2},
	}
	cases = append(cases, attachmentPoints...)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			f := h.withChains()
			g := c.run(t, h)
			if got := f.sinceOf(0, g.ID); !slices.Equal(got, c.want) {
				t.Errorf("calls %q, want %q", got, c.want)
			}
			if g.ChainGeneration != c.gen {
				t.Errorf("chain_generation %d, want %d", g.ChainGeneration, c.gen)
			}
			// Every start runs in a start of the chains, never in none (escalation_runs_generation_check).
			for _, call := range f.calls {
				if call.op == "start" && call.gen < 1 {
					t.Errorf("a start in generation %d", call.gen)
				}
			}
		})
	}
}

// attachmentPoints are the rows of an attachment in the table of TestChainPoints (C-32.FR-5, C-37.FR-4, FR-5, FR-6,
// FR-8): the Alert Group x, published and firing with its chains running, is attached by Bob to the main Alert Group
// m, published too, which is firing unless the row changes it first. An Attach stops its chains as at a start-over,
// whatever status it takes; following starts none; a Detach of a firing one, by a person or by the system after m
// resolved by itself, starts them over at their first step in a new start; a Detach of an acknowledged or snoozed one
// starts none. Where no Destination reaches x, its chains start at creation and restart only once on Detach.
var attachmentPoints = []struct {
	name string
	run  func(t *testing.T, h *harness) *dbgen.LockGroupsRow
	want []string
	gen  int64
}{
	{"an attach stops them as at a start-over", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		_, g := h.attachedPoint(t, nil)
		return g
	}, []string{"start all", "stop started_over"}, 1},
	{"an attach to an acknowledged main alert group stops them as at a start-over",
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			_, g := h.attachedPoint(t, func(m *dbgen.LockGroupsRow) { h.ok(t)(h.do(alice, CommandAcknowledge, m)) })
			return g
		}, []string{"start all", "stop started_over"}, 1},
	{"following an unacknowledge into firing starts none", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		m, g := h.attachedPoint(t, nil)
		h.ok(t)(h.do(alice, CommandAcknowledge, m))
		h.ok(t)(h.do(alice, CommandUnacknowledge, m))
		if g.Status != "firing" {
			t.Fatalf("followed into %s", g.Status)
		}
		return g
	}, []string{"start all", "stop started_over"}, 1},
	{"a detach of a firing alert group starts them over", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		_, g := h.attachedPoint(t, nil)
		h.detach(t, g)
		return g
	}, []string{"start all", "stop started_over", "start all"}, 2},
	{"a detach after an unreached creation starts them over only once",
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.people()
			m := h.firing(t, "m")
			h.publish(t, m, t0)
			h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
				if r.Unreached != nil {
					r.Unreached()
				}
				return nil
			})
			g := h.firing(t, "x")
			h.attach(t, g, m)
			h.detach(t, g)
			return g
		}, []string{"start all", "stop started_over", "start all"}, 2},
	{"a detach of an acknowledged alert group starts none", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		_, g := h.attachedPoint(t, func(m *dbgen.LockGroupsRow) { h.ok(t)(h.do(alice, CommandAcknowledge, m)) })
		h.detach(t, g)
		return g
	}, []string{"start all", "stop started_over"}, 1},
	{"a detach of a snoozed alert group starts none", func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		_, g := h.attachedPoint(t, func(m *dbgen.LockGroupsRow) { h.ok(t)(h.do(alice, CommandSnooze, m)) })
		h.detach(t, g)
		return g
	}, []string{"start all", "stop started_over"}, 1},
	{"a detach by the system after the main alert group resolved by itself starts them over",
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			m, g := h.attachedPoint(t, nil)
			h.resolve(t, 1)
			if m.Status != "resolved" || g.AttachedToID.Valid || g.Status != "firing" {
				t.Fatalf("main %s, attached %v %s", m.Status, g.AttachedToID, g.Status)
			}
			return g
		}, []string{"start all", "stop started_over", "start all"}, 2},
}

// attachedPoint is the setup of attachmentPoints: m, with the Alert 1, and x, with the Alert 2, both published at t0,
// m changed by main when set, then x attached to m by Bob.
func (h *harness) attachedPoint(t *testing.T, main func(m *dbgen.LockGroupsRow)) (m, g *dbgen.LockGroupsRow) {
	t.Helper()
	h.people()
	m, g = h.firing(t, "m"), h.firing(t, "x")
	h.publish(t, m, t0)
	h.publish(t, g, t0)
	if main != nil {
		main(m)
	}
	h.attach(t, g, m)
	return m, g
}

// TestDetachBeforeFirstPublication is C-37.FR-6 to FR-8 and C-34.FR-18: an Attach releases an Alert Group kept
// back since creation. If no Destination can publish it, its chains start on Detach, unless its own window keeps
// it back again. A later first Publication starts them only if they waited for it.
func TestDetachBeforeFirstPublication(t *testing.T) {
	for _, c := range []struct {
		name                    string
		system, reachable, kept bool
		acked, snoozed          bool
	}{
		{name: "by a person"},
		{name: "unacknowledged after detach", acked: true},
		{name: "snooze ends after detach", snoozed: true},
		{name: "snooze ends waiting for publication", snoozed: true, reachable: true},
		{name: "by the system", system: true},
		{name: "waiting for publication", reachable: true},
		{name: "kept back again", kept: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			h.paging()
			f := h.withChains()
			m := h.firingOn(t, 3, "m")
			switch {
			case c.acked:
				ackedByBob(t, h, pair{m: m})
			case c.snoozed:
				h.snoozeFor(t, m, time.Hour)
			}
			h.windowStarts(t)
			h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
				if r.Group.ID == m.ID && r.Unreached != nil {
					t.Error("a change of the attachment asked for the reach of the main alert group")
				}
				if r.Group.RouteID == 2 && !c.reachable && r.Unreached != nil {
					r.Unreached()
				}
				return nil
			})
			g := h.firing(t, "x")
			h.attach(t, g, m)
			if g.KeptBack || g.ChainGeneration != 0 ||
				!slices.Equal(h.maintenanceEntries(g), []string{started("71"), endedBy(false, "71", CauseAttached)}) {
				t.Fatalf("after attach: %v, generation %d", h.maintenanceEntries(g), g.ChainGeneration)
			}
			if !c.kept {
				h.windowEnds(t)
			}
			if c.system {
				h.resolve(t, 1)
			} else {
				h.detach(t, g)
			}
			if g.AttachedToID.Valid || g.KeptBack != c.kept || g.AckTimeoutStartedAt.Valid {
				t.Fatalf("after detach: attached %v, kept back %v, ack timeout %v", g.AttachedToID, g.KeptBack,
					g.AckTimeoutStartedAt)
			}
			check := func(want ...string) {
				t.Helper()
				if got := f.sinceOf(0, g.ID); !slices.Equal(got, want) || g.ChainGeneration != int64(len(want)) {
					t.Fatalf("calls %q, generation %d, want %q", got, g.ChainGeneration, want)
				}
			}
			if c.kept {
				check()
				h.windowEnds(t)
			}
			switch {
			case c.acked:
				check()
				h.ok(t)(h.svc.Unacknowledge(t.Context(), bob, g.PublicID))
			case c.snoozed:
				check()
				h.runUntil(t, g, t0.Add(time.Hour))
			}
			if c.reachable {
				check()
			} else {
				check("start all")
			}
			h.publish(t, g, h.clock.Now())
			check("start all")
		})
	}
}

// TestKeptBackStopsChains is C-34.FR-15, C-34.AC-9 and C-32.FR-12 in the dispatcher: the start of a window that keeps a
// published, firing Alert Group back stops its runs as at a start-over, started_over naming its maintenance_started,
// at its time, logged once committed; its Assignees and Unclaimed stay as they are, with no assignees_changed. Steps
// that come due while it is kept back are not the dispatcher's to refuse: the runs are stopped. The end of the window
// starts the chains over once, and makes it no longer Unclaimed; a Publication marked after it starts nothing more.
func TestKeptBackStopsChains(t *testing.T) {
	h, g, _ := assigneeHarness(t)
	f, ok := h.svc.d.chains.(*fakeChains)
	if !ok {
		t.Fatal("no fake chains")
	}
	h.reach(t, g, h.page(t, g, runID, 1, 0, owner), owner)
	g.Unclaimed = true
	changes, assignees := h.assigneeChanges(t, g), h.assignees(g)
	if !slices.Equal(assignees, []string{"pay:alice"}) {
		t.Fatalf("setup: assignees %v", assignees)
	}
	h.clock.Advance(time.Minute)
	from := len(f.calls)
	h.windowStarts(t)
	var started *fakeEntry
	for _, e := range h.entriesOf(g) {
		if e.Event.String == string(EventMaintenanceStarted) {
			started = e
		}
	}
	if got := f.since(from); started == nil || !slices.Equal(got, []string{"stop started_over"}) {
		t.Fatalf("calls %q, maintenance_started %v", got, started)
	}
	stop := f.calls[len(f.calls)-1].stop
	if stop.EventSeq != started.EventSeq.Int64 || !stop.At.Equal(h.clock.Now()) || stop.After == nil {
		t.Errorf("stop %+v, maintenance_started at %d", stop, started.EventSeq.Int64)
	}
	if !g.Unclaimed || !slices.Equal(h.assignees(g), assignees) ||
		!slices.Equal(h.assigneeChanges(t, g), changes) {
		t.Errorf("kept back: unclaimed %v, assignees %v, changes %v", g.Unclaimed, h.assignees(g),
			h.assigneeChanges(t, g))
	}
	h.clock.Advance(time.Hour)
	h.windowEnds(t)
	h.publish(t, g, h.clock.Now())
	if got := f.since(from); !slices.Equal(got, []string{"stop started_over", "start all"}) ||
		g.ChainGeneration != 2 || g.Unclaimed {
		t.Errorf("after the window: calls %q, generation %d, unclaimed %v", got, g.ChainGeneration, g.Unclaimed)
	}
}

// TestAttachStopsChains is C-37.FR-4 and C-37.AC-2 in the dispatcher: a firing Alert Group whose chain Paged and
// reached alice, Unclaimed, attached to a firing main Alert Group, has its runs stopped as at a start-over,
// started_over naming its attached, at its time, logged once committed; its Assignees and Unclaimed stay as they are,
// with no assignees_changed, and its ack timeout is not started instead. A step of a run made after the Attach is no
// longer the dispatcher's to refuse — the runs are stopped — but the Alert Group no longer escalates
// (Group.Escalates), which the engine checks before each step. Once the main Alert Group is acknowledged, the Alert
// Group follows into acknowledged and its Assignees are cleared with assignees_changed.
func TestAttachStopsChains(t *testing.T) {
	h, g, _ := assigneeHarness(t)
	h.paging()
	f, ok := h.svc.d.chains.(*fakeChains)
	if !ok {
		t.Fatal("no fake chains")
	}
	h.reach(t, g, h.page(t, g, runID, 1, 0, owner), owner)
	g.Unclaimed = true
	changes, assignees := h.assigneeChanges(t, g), h.assignees(g)
	m := h.firing(t, "m")
	h.publish(t, m, t0)
	h.clock.Advance(time.Minute)
	from := len(f.calls)
	h.attach(t, g, m)
	a := h.only(t, g, EventAttached)
	if got := f.sinceOf(from, g.ID); !slices.Equal(got, []string{"stop started_over"}) {
		t.Fatalf("calls %q", got)
	}
	stop := f.calls[slices.IndexFunc(f.calls[from:], func(c chainCall) bool { return c.group == g.ID })+from].stop
	if stop.EventSeq != a.EventSeq.Int64 || !stop.At.Equal(h.clock.Now()) || stop.After == nil {
		t.Errorf("stop %+v, attached at %d", stop, a.EventSeq.Int64)
	}
	if !g.Unclaimed || !slices.Equal(h.assignees(g), assignees) || !slices.Equal(h.assigneeChanges(t, g), changes) {
		t.Errorf("attached: unclaimed %v, assignees %v, changes %v", g.Unclaimed, h.assignees(g),
			h.assigneeChanges(t, g))
	}
	if d, _ := h.ackTimer(g); d != nil || g.AckTimeoutStartedAt.Valid {
		t.Errorf("an ack timeout instead: %v", d)
	}
	locked, err := lock(t.Context(), h.db, orgID, []int64{g.ID})
	if err != nil || locked[g.ID].Escalates() {
		t.Errorf("an attached alert group escalates: %v", err)
	}
	h.ok(t)(h.do(bob, CommandAcknowledge, m))
	if got := h.assigneeChanges(t, g); g.Status != "acknowledged" || len(h.assignees(g)) != 0 ||
		len(got) != len(changes)+1 || got[len(got)-1] != "" {
		t.Errorf("after the main alert group's acknowledge: %s, assignees %v, changes %q", g.Status, h.assignees(g),
			got)
	}
	if got := f.sinceOf(from, g.ID); !slices.Equal(got, []string{"stop started_over"}) {
		t.Errorf("calls after following %q", got)
	}
}

// TestMarkPublishedRendering: the mark of the first Publication renders as before the chains, without the mark of a
// change of configuration, whether or not it starts the chains: only the sync of the chains reads whether a change of
// configuration released the Publication (C-32.FR-5, ADR-0018).
func TestMarkPublishedRendering(t *testing.T) {
	for _, starts := range []bool{true, false} {
		h := newHarness(t)
		f := h.withChains()
		var rendered []Rendering
		h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
			rendered = append(rendered, r)
			return nil
		})
		g := h.firing(t, "x")
		rendered = nil
		if err := h.svc.MarkPublished(t.Context(), g.ID, t0, starts); err != nil {
			t.Fatal(err)
		}
		if len(rendered) != 1 || rendered[0].Configuration || rendered[0].Grows != nil || len(rendered[0].Events) != 0 {
			t.Errorf("starts %v: rendered %+v", starts, rendered)
		}
		if got := f.since(0); (len(got) == 1) != starts {
			t.Errorf("starts %v: calls %q", starts, got)
		}
	}
}

// TestChainStopNamesTheCommand: the runs are stopped with the lifecycle event of the change that stopped them, which
// "How it went" reads the actor of, and at its time.
func TestChainStopNamesTheCommand(t *testing.T) {
	h := newHarness(t)
	f := h.withChains()
	g := h.firing(t, "x")
	h.publish(t, g, t0)
	h.people()
	h.clock.Advance(time.Minute)
	if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
		t.Fatal(err)
	}
	stop := f.calls[len(f.calls)-1]
	if stop.op != "stop" || stop.stop.Command != StopAcknowledge || stop.stop.EventSeq != g.EventSeq ||
		!stop.stop.At.Equal(h.clock.Now()) || stop.stop.After == nil {
		t.Errorf("stop %+v, alert group at %d", stop, g.EventSeq)
	}
	if e := h.last(t, g); e.Event.String != "acknowledged" || e.EventSeq.Int64 != stop.stop.EventSeq {
		t.Errorf("last entry %+v", e.InsertTimelineEntryParams)
	}
}

// TestChainsAndConfiguration is C-32.FR-5 and C-32.AC-18: on a firing Alert Group that nobody owns, a change of
// configuration — the Minimum severity of its Route raised to critical, the evaluation of the Teams on a save that
// brings it a Team — starts no chain; an Acknowledge and an Unacknowledge then start the chains that apply.
func TestChainsAndConfiguration(t *testing.T) {
	t.Run("the minimum severity", func(t *testing.T) {
		u := newUpdates(t)
		f := u.withChains()
		u.publish(t, u.firing, t0)
		from := len(f.calls)
		u.clock.Advance(time.Minute)
		u.request("critical")
		u.round(t, u.worker)
		if u.firing.SeverityLevel != "critical" || len(f.calls) != from {
			t.Errorf("level %s, calls %q", u.firing.SeverityLevel, f.since(from))
		}
		u.people()
		for _, cmd := range []Command{CommandAcknowledge, CommandUnacknowledge} {
			if _, err := u.do(alice, cmd, u.firing); err != nil {
				t.Fatal(err)
			}
		}
		if got := f.since(from); !slices.Equal(got, []string{"stop acknowledge", "start all"}) {
			t.Errorf("after an acknowledge and an unacknowledge %q", got)
		}
	})
	t.Run("the evaluation of the teams on a save", func(t *testing.T) {
		e := newEvaluation(t)
		f := e.withChains()
		_, g := e.fire(t, 2, map[string]string{"alertname": "Latency", "cluster": "a", "team": "checkout"})
		e.publish(t, g, t0)
		from := len(f.calls)
		e.db.teamsOf().refs[checkoutTeam] = dbgen.ListTeamRefsRow{ID: checkoutTeam, PublicID: "TMCHECKOUTBBBB",
			Name: "checkout", Slug: "checkout"}
		e.clock.Advance(time.Minute)
		e.save(checkoutTeam)
		e.round(t, e.worker)
		if got := e.teamEntries(g); len(got) != 1 || len(f.calls) != from {
			t.Errorf("team entries %v, calls %q", got, f.since(from))
		}
	})
}

// TestChainsRanOut is C-32.FR-7, C-32.AC-5, C-17.FR-3 and C-17.FR-11: a step after which every run of the current
// start ran out makes the firing Alert Group Unclaimed, recording unclaimed once; a second such step records nothing;
// a chain that starts later, for a rise, ends Unclaimed while it runs, and it is Unclaimed again, with unclaimed, once
// that chain ran out too; Acknowledge ends it.
func TestChainsRanOut(t *testing.T) {
	h := newHarness(t)
	f := h.withChains()
	g := h.firing(t, "x")
	h.publish(t, g, t0)
	step := func(p ChainProgress) {
		t.Helper()
		after, err := h.svc.ChainStep(t.Context(), nil, g.ID, func(context.Context, *Group) (ChainProgress, error) {
			return p, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if after != nil {
			after(t.Context())
		}
	}
	unclaimed := func() int {
		n := 0
		for _, e := range h.entriesOf(g) {
			if e.Event.String == string(EventUnclaimed) {
				n++
			}
		}
		return n
	}
	h.clock.Advance(time.Minute)
	f.ranOut = false
	step(ChainProgress{RanOut: true, Changed: true})
	if g.Unclaimed || unclaimed() != 0 {
		t.Errorf("a chain still runs: unclaimed %v, %d entries", g.Unclaimed, unclaimed())
	}
	f.ranOut = true
	hints := h.hintsOf("alert-groups", g)
	step(ChainProgress{RanOut: true, Changed: true})
	if !g.Unclaimed || unclaimed() != 1 || h.hintsOf("alert-groups", g) != hints+1 {
		t.Errorf("every chain ran out: unclaimed %v, %d entries", g.Unclaimed, unclaimed())
	}
	if e := h.last(t, g); e.Kind != "timers" || e.Loudness.String != "quiet" || e.ActorKind != "system" {
		t.Errorf("unclaimed %+v", e.InsertTimelineEntryParams)
	}
	step(ChainProgress{RanOut: true})
	if unclaimed() != 1 {
		t.Errorf("a second run out recorded %d", unclaimed())
	}
	// A rise starts the chains for critical: no longer Unclaimed while they run.
	h.clock.Advance(time.Minute)
	h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x",
		"n": "2"}))
	if g.Unclaimed {
		t.Error("still Unclaimed after a chain started")
	}
	step(ChainProgress{RanOut: true})
	if !g.Unclaimed || unclaimed() != 2 {
		t.Errorf("after the later chain ran out: unclaimed %v, %d entries", g.Unclaimed, unclaimed())
	}
	h.people()
	if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
		t.Fatal(err)
	}
	if g.Unclaimed {
		t.Error("Unclaimed after an acknowledge")
	}
	// A step of a run on an Alert Group that is no longer firing records nothing.
	entries := len(h.entriesOf(g))
	step(ChainProgress{RanOut: true})
	if len(h.entriesOf(g)) != entries {
		t.Errorf("%d entries recorded on an acknowledged alert group", len(h.entriesOf(g))-entries)
	}
}

// TestEscalationStepSkipped is C-32.FR-14 and C-09.FR-22: each skip of a step records the Quiet
// escalation_step_skipped of the kind escalation, without Mentions, as Muster, with the run, the chain, the step and
// the reason, and the person of a skip of a person; the Timeline reads them with the chain, its name and the step, and
// a skip with an unknown reason is refused.
func TestEscalationStepSkipped(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.withChains()
	g := h.firing(t, "x")
	h.publish(t, g, t0)
	h.clock.Advance(time.Minute)
	skips := []StepSkip{
		{ChainEntry: ChainEntry{Run: runID, Chain: 5, ChainPublicID: "EC0000000000PA", ChainName: "payments", Step: 3},
			Reason: SkipSeverity},
		{ChainEntry: ChainEntry{Run: deletedRunID, Step: 2}, Reason: SkipViewer,
			Person: &PagedUser{ID: bobID, PublicID: "SRAAAAAAAAAAB0", Name: "Bob", Login: "bob"}},
	}
	after, err := h.svc.ChainStep(t.Context(), nil, g.ID, func(_ context.Context, locked *Group) (ChainProgress,
		error) {
		if locked.ID != g.ID || locked.Status != StatusFiring || locked.ChainGeneration != 1 {
			t.Errorf("locked %+v", locked)
		}
		return ChainProgress{Skips: skips, Changed: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after(t.Context())
	var got []*fakeEntry
	for _, e := range h.entriesOf(g) {
		if e.Event.String == string(EventEscalationStepSkipped) {
			got = append(got, e)
		}
	}
	if len(got) != 2 || got[0].Kind != "escalation" || got[0].Loudness.String != "quiet" || len(got[0].Mentions) != 0 ||
		got[0].ActorKind != "system" || got[0].Reason.String != SkipSeverity || got[0].EscalationRunID.Int64 != runID ||
		got[0].EscalationChainID.Int64 != 5 || got[0].StepNumber.Int32 != 3 || got[1].EscalationChainID.Valid ||
		!slices.Equal(got[1].PagedUserIds, []int64{bobID}) || got[1].Reason.String != SkipViewer {
		t.Fatalf("entries %+v", got)
	}
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Kinds: []Kind{KindEscalation}, Limit: 10,
		Ascending: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 || page.Entries[0].Chain == nil || page.Entries[0].Chain.PublicID != "EC0000000000PA" ||
		page.Entries[0].Chain.OwningTeam == nil || *page.Entries[0].Step != 3 || page.Entries[0].ChainName != "payments" ||
		page.Entries[1].Chain != nil || page.Entries[1].ChainName != "gone" || len(page.Entries[1].PagedUsers) != 1 ||
		page.Entries[1].PagedUsers[0].PublicID != "SRAAAAAAAAAAB0" {
		t.Errorf("timeline %+v", page.Entries)
	}
	// The skipped step 3 gives the condition of the run's own copy of it (C-32.FR-16): for critical only, in the
	// Working hours; the run of a deleted chain whose copy has no step 2 gives none.
	if c := page.Entries[0].Condition; c == nil || *c != (StepCondition{Severity: "critical", WorkingHoursOnly: true}) ||
		page.Entries[1].Condition != nil || len(page.Entries[0].DestinationTypes) != 0 ||
		page.Entries[0].DestinationTypes == nil {
		t.Errorf("conditions %+v %+v", page.Entries[0], page.Entries[1])
	}
	if h.hintsOf("alert-group", g) == 0 {
		t.Error("no alert-group hint")
	}
	_, err = h.svc.ChainStep(t.Context(), nil, g.ID, func(context.Context, *Group) (ChainProgress, error) {
		return ChainProgress{Skips: []StepSkip{{Reason: "bored"}}}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "bored") {
		t.Errorf("an unknown reason: %v", err)
	}
}

// TestTimelinePageFields is C-32.FR-19: the Timeline reads, with the escalation entries of Pages, the Team of a
// page_team step's paged, the word for everyone in the chat, and the importance of a Page of people on its paged and
// its page_not_delivered; an entry that has none of them gives none.
func TestTimelinePageFields(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	h.db.teamsOf().refs[3] = dbgen.ListTeamRefsRow{ID: 3, PublicID: "TM0000000000DE", Name: "devops", Slug: "devops"}
	targets.targets = []PageTarget{{DestinationID: 11, Source: PageSourceRoute, Linked: []int64{owner}}}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{
		{ChainEntry: paymentsStep, People: []int64{owner, bobID}, Importance: "important"},
		{ChainEntry: paymentsStep, Team: 3, Seq: 1},
		{ChainEntry: paymentsStep, Everyone: "here", Seq: 2},
	}}); err != nil {
		t.Fatal(err)
	}
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Kinds: []Kind{KindEscalation}, Limit: 10,
		Ascending: true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Entries {
		s := e.Event
		if e.Team != nil {
			s += "/team:" + e.Team.Slug
		}
		if e.Everyone != nil {
			s += "/everyone:" + *e.Everyone
		}
		if e.Importance != nil {
			s += "/" + *e.Importance
		}
		got = append(got, s)
	}
	want := []string{"paged/important", "page_not_delivered/important", "paged/team:devops", "paged/everyone:here"}
	if !slices.Equal(got, want) {
		t.Errorf("entries %v, want %v", got, want)
	}
}

// TestTimelinePageDestinationTypes is C-32.FR-8, FR-16 and FR-19 on the Timeline: the paged and page_not_delivered of
// a Page by Mention give the types of the Destinations its own Page wrote its Thread replies in, which the Page keeps
// — a later Page of the same step and person, which wrote in one Destination only, gives its own —, a Page of a Team
// written before migration 0058, which keeps none, gives those of its own Thread replies, and each entry of a step the
// condition the run's own copy of the step has.
func TestTimelinePageDestinationTypes(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	h.db.teamsOf().refs[3] = dbgen.ListTeamRefsRow{ID: 3, PublicID: "TM0000000000DE", Name: "devops", Slug: "devops"}
	targets.targets = []PageTarget{{DestinationID: 11, Type: "mattermost", Source: PageSourceRoute,
		Linked: []int64{owner}}, {DestinationID: 12, Type: "telegram", Source: PageSourceRoute, Linked: []int64{owner}}}
	step3 := paymentsStep
	step3.Step = 3
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{
		{ChainEntry: paymentsStep, People: []int64{owner, bobID}, Importance: "normal"},
		{ChainEntry: step3, Team: 3, Seq: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	targets.targets = targets.targets[1:]
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{
		{ChainEntry: paymentsStep, People: []int64{bobID}, Importance: "normal", Again: true}}}); err != nil {
		t.Fatal(err)
	}
	pages := h.db.pages.list
	if len(pages) != 3 {
		t.Fatalf("pages %+v", pages)
	}
	pages[1].DestinationTypes = nil
	h.db.pages.types = map[int64][]string{pages[0].id: {"slack"}, pages[1].id: {"mattermost"}, pages[2].id: {"slack"}}
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Kinds: []Kind{KindEscalation}, Limit: 10,
		Ascending: true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Entries {
		s := fmt.Sprintf("%s/%d:%s", e.Event, *e.Step, strings.Join(e.DestinationTypes, ","))
		if c := e.Condition; c != nil {
			s += fmt.Sprintf("/%s/%t", c.Severity, c.WorkingHoursOnly)
		}
		got = append(got, s)
	}
	want := []string{"paged/1:mattermost,telegram/any/false", "page_not_delivered/1:mattermost,telegram/any/false",
		"paged/3:mattermost/critical/true", "paged/1:telegram/any/false", "page_not_delivered/1:telegram/any/false"}
	if !slices.Equal(got, want) {
		t.Errorf("entries\n%v\nwant\n%v", got, want)
	}
	h.db.fail["ListTimelinePages"] = errors.New("boom")
	if _, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Kinds: []Kind{KindEscalation},
		Limit: 10}); err == nil {
		t.Error("a failure to read the pages")
	}
}

// TestPageOfEntry: an entry of a Page by Mention is linked to the latest Page of its run and step made at or before it
// that names everyone it names — with its reason for a page_not_delivered — or its Team or token; an entry of a call,
// of no run or of nobody is not linked, and a Page made after an entry, of another step or run, or that recorded
// another reason for the person is not its Page.
func TestPageOfEntry(t *testing.T) {
	row := func(id, run int64, step int32, at time.Duration, users []int64, reasons []string) dbgen.ListTimelinePagesRow {
		return dbgen.ListTimelinePagesRow{ID: id, RunID: run, StepNumber: step, CreatedAt: t0.Add(at), UserIds: users,
			UserReasons: reasons}
	}
	team := row(3, runID, 2, 0, []int64{}, []string{})
	team.TeamID = pgtype.Int8{Int64: 3, Valid: true}
	here := row(5, runID, 2, 0, []int64{}, []string{})
	here.Everyone = pgtype.Text{String: "here", Valid: true}
	// Two Pages of step 1 that both missed alice once their replies ended: the first made at +2m and ended at +6m, the
	// second, a later Mention of her rule, made at +3m and ended at +9m.
	first := row(6, runID, 1, 2*time.Minute, []int64{owner}, []string{PageRepliesFailed})
	first.EndedAt = pgtype.Timestamptz{Time: t0.Add(6 * time.Minute), Valid: true}
	second := row(7, runID, 1, 3*time.Minute, []int64{owner}, []string{PageRepliesFailed})
	second.EndedAt = pgtype.Timestamptz{Time: t0.Add(9 * time.Minute), Valid: true}
	pages := []dbgen.ListTimelinePagesRow{
		row(1, runID, 1, 0, []int64{owner, bobID}, []string{"", PageNoAccountLink}),
		team, here, row(4, deletedRunID, 1, 0, []int64{bobID}, []string{""}),
		row(2, runID, 1, time.Minute, []int64{bobID}, []string{PageRepliesFailed}), first, second,
	}
	entry := func(event Event, at time.Duration, reason string, ids ...int64) TimelineEntry {
		e := TimelineEntry{Kind: KindEscalation, Event: string(event), At: t0.Add(at), Step: ptr(1), runID: runID,
			pagedIDs: ids}
		if reason != "" {
			e.Reason = &reason
		}
		return e
	}
	teamEntry := entry(EventPaged, 0, "")
	teamEntry.Step, teamEntry.teamID = ptr(2), 3
	hereEntry := entry(EventPaged, 0, "")
	hereEntry.Step, hereEntry.Everyone = ptr(2), ptr("here")
	call := entry(EventPageNotDelivered, 0, PageCallRefused, bobID)
	call.gatewayID = 77
	noRun := entry(EventPaged, 0, "", bobID)
	noRun.runID = 0
	for i, c := range []struct {
		e    TimelineEntry
		want int64
	}{
		{entry(EventPageNotDelivered, 0, PageNoAccountLink, bobID), 1},
		{entry(EventPageNotDelivered, 5*time.Minute, PageRepliesFailed, bobID), 2},
		{entry(EventPageNotDelivered, 5*time.Minute, PageNoAccountLink, bobID), 1},
		{entry(EventPaged, 0, "", owner, bobID), 1},
		{entry(EventPaged, 2*time.Minute, "", bobID), 2},
		{teamEntry, 3},
		{hereEntry, 5},
		{entry(EventPageNotDelivered, 0, PageRepliesFailed, owner), 0},
		{entry(EventPaged, -time.Minute, "", bobID), 0},
		{entry(EventPaged, 0, ""), 0},
		// The end of the first Page's replies at +6m is its own, though the second was made since and missed her too.
		{entry(EventPageNotDelivered, 6*time.Minute, PageRepliesFailed, owner), 6},
		{entry(EventPageNotDelivered, 9*time.Minute, PageRepliesFailed, owner), 7},
		{entry(EventPaged, 2*time.Minute, "", owner), 6},
		{entry(EventPaged, 3*time.Minute, "", owner), 7},
	} {
		var got int64
		if p := pageOfEntry(pages, c.e); p != nil {
			got = p.ID
		}
		if got != c.want || !pageEntry(c.e) {
			t.Errorf("%d: page %d, want %d", i, got, c.want)
		}
	}
	for _, e := range []TimelineEntry{call, noRun, {Kind: KindEscalation, Event: string(EventEscalationStepSkipped),
		runID: runID, Step: ptr(1)}} {
		if pageEntry(e) {
			t.Errorf("an entry of no page by mention %+v", e)
		}
	}
}

// TestRunStepConditions: the conditions of the steps of a run's own copy by their numbers, any when the copy has none;
// none for a wait, a repeat and a number the copy does not have; a copy that is no JSON array of steps fails.
func TestRunStepConditions(t *testing.T) {
	got, err := RunStepConditions([]byte(`[{"number":1,"kind":"page_team","working_hours_only":true},` +
		`{"number":2,"kind":"wait","wait_seconds":600,"severity_condition":"any"},{"number":3,"kind":"repeat"},` +
		`{"number":4,"kind":"call","severity_condition":"below_critical"}]`))
	if err != nil {
		t.Fatal(err)
	}
	if c := got[1]; c == nil || *c != (StepCondition{Severity: "any", WorkingHoursOnly: true}) {
		t.Errorf("step 1: %+v", c)
	}
	if c := got[4]; c == nil || *c != (StepCondition{Severity: "below_critical"}) {
		t.Errorf("step 4: %+v", c)
	}
	for _, n := range []int{2, 3, 5} {
		if c := got[n]; c != nil {
			t.Errorf("step %d: %+v", n, c)
		}
	}
	if _, err := RunStepConditions([]byte(`{`)); err == nil {
		t.Error("a broken copy")
	}
}

// TestChainStepFailures: a step whose function fails, or whose Alert Group is gone, changes nothing; a failure of the
// runs fails the change that asked them.
func TestChainStepFailures(t *testing.T) {
	h := newHarness(t)
	f := h.withChains()
	g := h.firing(t, "x")
	errBoom := errors.New("boom")
	if _, err := h.svc.ChainStep(t.Context(), nil, g.ID, func(context.Context, *Group) (ChainProgress, error) {
		return ChainProgress{}, errBoom
	}); !errors.Is(err, errBoom) {
		t.Errorf("a failing step: %v", err)
	}
	called := false
	after, err := h.svc.ChainStep(t.Context(), nil, 9999, func(context.Context, *Group) (ChainProgress, error) {
		called = true
		return ChainProgress{}, nil
	})
	if err != nil || after != nil || called {
		t.Errorf("a missing alert group: %v %v", err, called)
	}
	f.err = errBoom
	if err := h.svc.MarkPublished(t.Context(), g.ID, t0, true); !errors.Is(err, errBoom) {
		t.Errorf("a failing start: %v", err)
	}
	f.err = nil
	h.publish(t, g, t0)
	f.err, f.ranOut = errBoom, true
	if _, err := h.svc.ChainStep(t.Context(), nil, g.ID, func(context.Context, *Group) (ChainProgress, error) {
		return ChainProgress{RanOut: true}, nil
	}); !errors.Is(err, errBoom) {
		t.Errorf("a failing ran out: %v", err)
	}
	h.people()
	if _, err := h.do(alice, CommandAcknowledge, g); !errors.Is(err, errBoom) {
		t.Errorf("a failing stop: %v", err)
	}
}

// TestChainStateOf: the chains run only while the Alert Group is firing, once published or started without a
// Destination, and not kept back by Maintenance windows; nor does its ack timeout run while it is kept back.
func TestChainStateOf(t *testing.T) {
	for _, c := range []struct {
		s    timerState
		want bool
	}{
		{timerState{status: StatusFiring}, false},
		{timerState{status: StatusFiring, published: true}, true},
		{timerState{status: StatusFiring, generation: 1}, true},
		{timerState{status: StatusAcknowledged, published: true, generation: 1}, false},
		{timerState{status: StatusResolved, published: true, severity: organization.SeverityCritical}, false},
		{timerState{status: StatusFiring, published: true, generation: 1, keptBack: true}, false},
	} {
		if got := c.s.chainsRun(); got != c.want {
			t.Errorf("%+v: %v", c.s, got)
		}
	}
	if (timerState{status: StatusFiring, published: true, keptBack: true}).ackTimeoutRuns() ||
		!(timerState{status: StatusFiring, published: true}).ackTimeoutRuns() {
		t.Error("the ack timeout of a kept-back alert group")
	}
}

// unclaimedUnreached creates an Alert Group that no Destination reaches, whose chains start at once and run out, so
// that it is Unclaimed without ever being published; it returns its Alert.
func (h *harness) unclaimedUnreached(t *testing.T) int64 {
	t.Helper()
	f := h.withChains()
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		if r.Unreached != nil {
			r.Unreached()
		}
		return nil
	})
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	f.ranOut = true
	after, err := h.svc.ChainStep(t.Context(), nil, g.ID, func(context.Context, *Group) (ChainProgress, error) {
		return ChainProgress{RanOut: true, Changed: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after(t.Context())
	if !g.Unclaimed || g.FirstPublishedAt.Valid {
		t.Fatalf("setup: unclaimed %v, published %v", g.Unclaimed, g.FirstPublishedAt.Valid)
	}
	return a
}

// TestUnclaimedUnpublishedLeavesFiring is C-17.FR-3 and C-32.FR-7: an Alert Group that no Destination reaches,
// Unclaimed once its chains ran out without a Publication, stops being Unclaimed when it stops being firing — by
// Acknowledge, Snooze, Resolve or a resolve by its Alerts — and the change is saved (alert_groups_unclaimed_check).
func TestUnclaimedUnpublishedLeavesFiring(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		run    func(t *testing.T, h *harness, a int64) error
	}{
		{"acknowledge", "acknowledged", func(t *testing.T, h *harness, a int64) error {
			_, err := h.do(alice, CommandAcknowledge, h.groupOf(t, a))
			return err
		}},
		{"snooze", "snoozed", func(t *testing.T, h *harness, a int64) error {
			_, err := h.do(alice, CommandSnooze, h.groupOf(t, a))
			return err
		}},
		{"resolve", "resolved", func(t *testing.T, h *harness, a int64) error {
			_, err := h.do(alice, CommandResolve, h.groupOf(t, a))
			return err
		}},
		{"a resolve by the alerts", "resolved", func(_ *testing.T, h *harness, a int64) error {
			h.db.alerts[a].Status = "resolved"
			_, err := h.apply(ingest.ChangeResolved, a)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			a := h.unclaimedUnreached(t)
			if err := c.run(t, h, a); err != nil {
				t.Fatal(err)
			}
			if g := h.groupOf(t, a); g.Status != c.status || g.Unclaimed {
				t.Errorf("status %s, unclaimed %v", g.Status, g.Unclaimed)
			}
		})
	}
}
