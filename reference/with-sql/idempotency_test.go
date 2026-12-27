package main

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/data/idempotency"
)

// SQLite exercises the portable question-mark queries with a real file and
// independent connections. It does not certify MySQL or PostgreSQL.
func TestSQLClaimAcrossConnectionsAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claims.db")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return db
	}
	ctx := t.Context()
	first, second := open(), open()
	if _, err := first.ExecContext(ctx, `CREATE TABLE idempotency_keys (key TEXT PRIMARY KEY, request_hash TEXT, status TEXT, response BLOB, created_at TIMESTAMP, updated_at TIMESTAMP, expires_at TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	// Text-backed timestamps sort by wall time. Force mixed offsets on every host.
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.FixedZone("east", 8*3600))
	cfg := idempotency.SQLConfig{Dialect: idempotency.DialectMySQL, Now: func() time.Time { return now }}
	stores := []*idempotency.SQLStore{idempotency.NewSQLStore(first, cfg), idempotency.NewSQLStore(second, cfg)}
	type result struct {
		inserted bool
		err      error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, s := range stores {
		go func() {
			<-start
			ok, err := s.PutIfAbsent(ctx, idempotency.Record{Key: "one", RequestHash: "same", ExpiresAt: now.UTC().Add(time.Hour)})
			results <- result{ok, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.inserted == b.inserted {
		t.Fatalf("claims: %+v %+v", a, b)
	}
	if err := stores[0].Complete(ctx, "one", []byte("saved")); err != nil {
		t.Fatal(err)
	}
	tx, err := second.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM idempotency_keys WHERE key='one'"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, db := range []*sql.DB{first, second} {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	reopened := idempotency.NewSQLStore(open(), cfg)
	if got, ok, err := reopened.Get(ctx, "one"); err != nil || !ok || got.Status != idempotency.StatusCompleted || string(got.Response) != "saved" {
		t.Fatalf("after rollback and reopen: %+v %t %v", got, ok, err)
	}
}
