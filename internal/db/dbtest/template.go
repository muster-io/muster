// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package dbtest

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// Template is a database prepared once per server and test process, of which NewDatabaseFrom gives each test a copy
// (CREATE DATABASE … TEMPLATE): copying it takes a fraction of the time that applying the migrations to the database
// of each test takes. It is prepared by the first test that asks for a copy on a server, so a test run with -run gets
// it as well; a preparation that failed fails every test that asks for a copy on that server, with its error. The
// template database goes with the server's container when Main ends.
type Template struct {
	name    string
	prepare func(ctx context.Context, url string) error

	mu     sync.Mutex
	builds map[string]*build
}

// build is the template database on one server.
type build struct {
	once     sync.Once
	database string
	err      error
}

// NewTemplate returns a template whose database prepare fills in, given its URL; name, of lower-case letters, digits
// and underscores, is part of the database's name. Prepare closes every connection it opened before it returns:
// PostgreSQL copies no database that a session is connected to.
func NewTemplate(name string, prepare func(ctx context.Context, url string) error) *Template {
	return &Template{name: name, prepare: prepare, builds: map[string]*build{}}
}

// NewDatabaseFrom creates a database for the test as a copy of tpl on s, preparing tpl on s first if no test of the
// process has, and drops it when the test ends; it returns its URL. The preparation ignores the end of the test that
// runs it, within startTimeout: its outcome is every later test's too.
func (s Server) NewDatabaseFrom(t testing.TB, tpl *Template) string {
	t.Helper()
	b := tpl.on(s)
	b.once.Do(func() { b.database, b.err = s.createTemplate(context.WithoutCancel(t.Context()), tpl) })
	if b.err != nil {
		t.Fatalf("prepare the template %s on PostgreSQL %s: %v", tpl.name, s.Version, b.err)
	}
	return s.newDatabase(t, b.database)
}

// on is the build of tpl on s.
func (tpl *Template) on(s Server) *build {
	tpl.mu.Lock()
	defer tpl.mu.Unlock()
	b, ok := tpl.builds[s.URL]
	if !ok {
		b = &build{}
		tpl.builds[s.URL] = b
	}
	return b
}

// createTemplate creates the database of tpl on s, has tpl's prepare fill it in and closes it to connections, so that
// no session holds up a copy; it returns its name.
func (s Server) createTemplate(ctx context.Context, tpl *Template) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	name := "muster_template_" + tpl.name + "_" + strings.ToLower(rand.Text()[:8])
	if err := s.exec(ctx, "CREATE DATABASE "+quote(name)); err != nil {
		return "", fmt.Errorf("create the database %s: %w", name, err)
	}
	u, err := s.databaseURL(name)
	if err != nil {
		return "", err
	}
	if err := tpl.prepare(ctx, u); err != nil {
		return "", err
	}
	if err := s.exec(ctx, "ALTER DATABASE "+quote(name)+" WITH ALLOW_CONNECTIONS false IS_TEMPLATE true"); err != nil {
		return "", fmt.Errorf("close the database %s to connections: %w", name, err)
	}
	return name, nil
}
