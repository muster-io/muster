// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package dbtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LockRowsLoops runs f on a connection to the database at connString that sends the executed plan of every statement
// back as a notice (auto_explain), with hash and merge joins off, so that a row choice joined to its own table is
// planned as a nested loop; it returns the most times any LockRows node ran in one statement. A claim whose
// LIMIT … FOR UPDATE SKIP LOCKED choice runs more than once per call rescans and relocks it for every row of the
// table it updates.
func LockRowsLoops(t testing.TB, connString string, f func(ctx context.Context, conn *pgx.Conn)) int {
	t.Helper()
	most := 0
	for _, p := range loggedPlans(t, connString, []string{"SET auto_explain.log_analyze = on", "SET enable_hashjoin = off",
		"SET enable_mergejoin = off"}, f) {
		most = max(most, lockRowsLoops(t, p))
	}
	return most
}

// Querier is what the generated queries of every package run on: a pool, a connection or a transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DeletesBatchOnce checks del, a statement that deletes at most a batch of rows chosen with LIMIT … FOR UPDATE SKIP
// LOCKED, over the backlog of more than two batches that seed inserts into tables: with the statistics of tables
// analyzed before seed, as muster migrate leaves them until autovacuum analyzes them again, and with those of the
// backlog, run on a connection of pool and on one that plans it as a nested loop over the table it deletes from
// (LockRowsLoops), each in a transaction rolled back after it, it deletes exactly the batch of the rows that eligible
// counts and none of those that kept counts, and the run planned as a nested loop chooses its batch once. A batch
// chosen in a subquery that a plan scans again for each row it deletes, as one that expects a single row to delete
// does, skips the rows the statement already deleted, as locked by itself, and takes more than the batch.
func DeletesBatchOnce(t testing.TB, pool *pgxpool.Pool, tables []string, seed func(),
	eligible, kept func(q Querier) int64, del func(ctx context.Context, q Querier, batch int32) (int64, error)) {
	t.Helper()
	const batch = 3
	ctx := t.Context()
	analyze := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, "ANALYZE "+strings.Join(tables, ", ")); err != nil {
			t.Fatal(err)
		}
	}
	analyze()
	seed()
	backlog, stay := eligible(pool), kept(pool)
	if backlog <= 2*batch || stay == 0 {
		t.Fatalf("a backlog of %d rows and %d to keep, want more than %d and some", backlog, stay, 2*batch)
	}
	type outcome struct {
		n, left, still int64
		err            error
	}
	// run deletes a batch in a transaction of begin, counts what is left in it and rolls it back.
	run := func(ctx context.Context, begin func(context.Context) (pgx.Tx, error)) outcome {
		tx, err := begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		var o outcome
		o.n, o.err = del(ctx, tx, batch)
		o.left, o.still = eligible(tx), kept(tx)
		return o
	}
	// check reports o and fails t unless it deleted exactly the batch; loops, when not negative, is how many times
	// the statement chose its batch.
	check := func(how string, o outcome, loops int) {
		t.Helper()
		chose := ""
		if loops >= 0 {
			chose = fmt.Sprintf(", chose it %d times", loops)
		}
		if o.err != nil || o.n != batch || o.left != backlog-batch || o.still != stay || (loops >= 0 && loops != 1) {
			t.Errorf("%s: deleted %d of a batch of %d%s, %v; %d of %d eligible rows left, %d of %d kept", how, o.n,
				batch, chose, o.err, o.left, backlog, o.still, stay)
		} else {
			t.Logf("%s: deleted %d of a batch of %d%s; %d of %d eligible rows left, %d of %d kept", how, o.n, batch,
				chose, o.left, backlog, o.still, stay)
		}
	}
	for i, stats := range []string{"statistics from before the backlog", "statistics of the backlog"} {
		if i > 0 {
			analyze()
		}
		check(stats+", on a pool connection", run(ctx, pool.Begin), -1)
		var nested outcome
		loops := LockRowsLoops(t, pool.Config().ConnString(), func(ctx context.Context, c *pgx.Conn) {
			nested = run(ctx, c.Begin)
		})
		check(stats+", planned as a nested loop", nested, loops)
	}
}

// UpdateScans runs f on a connection to the database at connString that plans every prepared statement as mode, a
// plan_cache_mode, says and sends the plan of every statement it executes back as a notice (auto_explain); for every
// UPDATE among them it returns how its plan reads the table it updates, each scan of that table under the alias of the
// UPDATE as EXPLAIN names it: "Seq Scan on deliveries d" or "Index Scan using deliveries_pkey on deliveries d".
func UpdateScans(t testing.TB, connString, mode string, f func(ctx context.Context, conn *pgx.Conn)) []string {
	t.Helper()
	var scans []string
	for _, p := range loggedPlans(t, connString, []string{"SET plan_cache_mode = " + mode}, f) {
		var top planNode
		if err := json.Unmarshal(p, &top); err != nil {
			t.Fatalf("plan %s: %v", p, err)
		}
		if top.Type == "ModifyTable" && top.Operation == "Update" {
			scans = append(scans, top.scansOf(top.Relation, top.Alias)...)
		}
	}
	return scans
}

// RowsRead runs f on a connection to the database at connString that plans every prepared statement as mode, a
// plan_cache_mode, says and sends the executed plan of every statement back as a notice (auto_explain with
// log_analyze); it returns how many rows of relation the scans under alias, or under any alias when alias is empty,
// read in all those plans together, every loop counted: those they returned and those their filters removed. A claim
// whose plan cannot see its limit and misjudges its filters reads every due row to choose a batch.
func RowsRead(t testing.TB, connString, mode, relation, alias string,
	f func(ctx context.Context, conn *pgx.Conn)) float64 {
	t.Helper()
	read := 0.0
	for _, p := range loggedPlans(t, connString, []string{"SET plan_cache_mode = " + mode,
		"SET auto_explain.log_analyze = on", "SET auto_explain.log_timing = off"}, f) {
		read += rowsRead(t, p, relation, alias)
	}
	return read
}

// rowsRead is the rows the scans of relation under alias, any alias when it is empty, at the plan node raw and below
// it read, every loop counted.
func rowsRead(t testing.TB, raw json.RawMessage, relation, alias string) float64 {
	var node struct {
		Relation string            `json:"Relation Name"`
		Alias    string            `json:"Alias"`
		Rows     float64           `json:"Actual Rows"`
		Removed  float64           `json:"Rows Removed by Filter"`
		Loops    float64           `json:"Actual Loops"`
		Plans    []json.RawMessage `json:"Plans"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatalf("plan node %s: %v", raw, err)
	}
	read := 0.0
	if node.Relation == relation && (alias == "" || node.Alias == alias) {
		read = (node.Rows + node.Removed) * node.Loops
	}
	for _, child := range node.Plans {
		read += rowsRead(t, child, relation, alias)
	}
	return read
}

// planNode is a node of an EXPLAIN plan in JSON.
type planNode struct {
	Type      string     `json:"Node Type"`
	Operation string     `json:"Operation"`
	Relation  string     `json:"Relation Name"`
	Alias     string     `json:"Alias"`
	Index     string     `json:"Index Name"`
	Plans     []planNode `json:"Plans"`
}

// scansOf names every scan of relation under alias at n and below it.
func (n planNode) scansOf(relation, alias string) []string {
	var out []string
	if n.Type != "ModifyTable" && n.Relation == relation && n.Alias == alias {
		s := n.Type
		if n.Index != "" {
			s += " using " + n.Index
		}
		out = append(out, s+" on "+relation+" "+alias)
	}
	for _, c := range n.Plans {
		out = append(out, c.scansOf(relation, alias)...)
	}
	return out
}

// loggedPlans runs f on a connection to the database at connString, after settings, that sends the plan of every
// statement it executes back as a notice (auto_explain, in JSON); it returns the top node of each plan.
func loggedPlans(t testing.TB, connString string, settings []string,
	f func(ctx context.Context, conn *pgx.Conn)) []json.RawMessage {
	t.Helper()
	cfg, err := pgx.ParseConfig(connString)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var plans []string
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		if i := strings.IndexByte(n.Message, '{'); i >= 0 && strings.Contains(n.Message, "plan:") {
			mu.Lock()
			plans = append(plans, n.Message[i:])
			mu.Unlock()
		}
	}
	ctx := t.Context()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	for _, stmt := range append([]string{"LOAD 'auto_explain'", "SET auto_explain.log_min_duration = 0",
		"SET auto_explain.log_format = 'json'", "SET auto_explain.log_level = 'notice'",
		"SET client_min_messages = 'notice'"}, settings...) {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	f(ctx, conn)
	mu.Lock()
	defer mu.Unlock()
	if len(plans) == 0 {
		t.Fatal("no plan was logged")
	}
	out := make([]json.RawMessage, 0, len(plans))
	for _, p := range plans {
		var doc struct {
			Plan json.RawMessage `json:"Plan"`
		}
		if err := json.Unmarshal([]byte(p), &doc); err != nil {
			t.Fatalf("plan %s: %v", p, err)
		}
		out = append(out, doc.Plan)
	}
	return out
}

// lockRowsLoops is the most loops of a LockRows node in the plan node raw and below it.
func lockRowsLoops(t testing.TB, raw json.RawMessage) int {
	var node struct {
		Type  string            `json:"Node Type"`
		Loops float64           `json:"Actual Loops"`
		Plans []json.RawMessage `json:"Plans"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatalf("plan node %s: %v", raw, err)
	}
	most := 0
	if node.Type == "LockRows" {
		most = int(node.Loops)
	}
	for _, child := range node.Plans {
		most = max(most, lockRowsLoops(t, child))
	}
	return most
}
