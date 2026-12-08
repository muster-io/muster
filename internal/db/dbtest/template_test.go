// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package dbtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestMain(m *testing.M) {
	os.Exit(Main(context.Background(), m))
}

// TestIntegrationTemplate: tests that copy a template at once on a server prepare it once; each copy holds what the
// preparation made, and what a test changes in its copy reaches neither the template nor another copy.
func TestIntegrationTemplate(t *testing.T) {
	var prepared atomic.Int32
	tpl := NewTemplate("dbtest", func(ctx context.Context, url string) error {
		prepared.Add(1)
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			return err
		}
		_, err = conn.Exec(ctx, "CREATE TABLE prepared (n int); INSERT INTO prepared VALUES (1)")
		return errors.Join(err, conn.Close(ctx))
	})
	ForEach(t, func(t *testing.T, s Server) {
		before := prepared.Load()
		t.Run("copies", func(t *testing.T) {
			for i := range 6 {
				t.Run(strconv.Itoa(i), func(t *testing.T) {
					t.Parallel()
					u := s.NewDatabaseFrom(t, tpl)
					conn, err := pgx.Connect(t.Context(), u)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close(context.WithoutCancel(t.Context()))
					var rows string
					if err := conn.QueryRow(t.Context(), "SELECT string_agg(n::text, ',') FROM prepared").
						Scan(&rows); err != nil || rows != "1" {
						t.Errorf("the copy holds %q, %v; want the row of the preparation alone", rows, err)
					}
					if _, err := conn.Exec(t.Context(), "INSERT INTO prepared VALUES ($1)", i+2); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
		if n := prepared.Load() - before; n != 1 {
			t.Errorf("prepared %d times on PostgreSQL %s, want once", n, s.Version)
		}
	})
}

// TestIntegrationTemplateFails: a preparation that fails fails every test that asks for a copy, each with its error,
// and runs once.
func TestIntegrationTemplateFails(t *testing.T) {
	var prepared atomic.Int32
	tpl := NewTemplate("failing", func(context.Context, string) error {
		prepared.Add(1)
		return errors.New("no schema today")
	})
	ForEach(t, func(t *testing.T, s Server) {
		before := prepared.Load()
		want := "prepare the template failing on PostgreSQL " + s.Version + ": no schema today"
		for range 2 {
			r := &fatalRecorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.NewDatabaseFrom(r, tpl)
			}()
			<-done
			if r.fatal != want {
				t.Errorf("failed with %q, want %q", r.fatal, want)
			}
		}
		if n := prepared.Load() - before; n != 1 {
			t.Errorf("prepared %d times, want once", n)
		}
	})
}

// fatalRecorder records the message of Fatalf and ends the goroutine that called it, as testing.T does, without
// failing the test.
type fatalRecorder struct {
	testing.TB
	fatal string
}

func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}
