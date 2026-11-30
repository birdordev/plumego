package app

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
)

func TestDatabasePoolDefaults(t *testing.T) {
	db := sql.OpenDB(nil)
	t.Cleanup(func() { _ = db.Close() })
	for _, tc := range []struct {
		command, override string
		open              int
	}{
		{command: "api", open: 0},
		{command: "worker", open: 2},
		{command: "controller", open: 4},
		{command: "workload-controller", open: 8},
		{command: "billing-pull-controller", open: 4},
		{command: "idle-schedule", open: 4},
		{command: "kvm-evacuation-controller", open: 2},
		{command: "event-publisher", open: 2},
		{command: "worker", override: "7", open: 7},
	} {
		if err := configureDatabasePool(db, tc.command, tc.override); err != nil || db.Stats().MaxOpenConnections != tc.open {
			t.Fatalf("%s (%q): open=%d want=%d, err=%v", tc.command, tc.override, db.Stats().MaxOpenConnections, tc.open, err)
		}
	}
	for _, invalid := range []string{"0", "-1", "1.5", "many", " 2"} {
		if err := configureDatabasePool(db, "worker", invalid); err == nil {
			t.Fatalf("accepted connection limit %q", invalid)
		}
	}
}

func TestAcceptanceWorkerDatabaseConnectionBudget(t *testing.T) {
	db := dbtest.Open(t)
	if err := configureDatabasePool(db, "worker", "1"); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	waitCount := db.Stats().WaitCount
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	extra, err := db.Conn(ctx)
	if extra != nil {
		_ = extra.Close()
		t.Fatal("worker acquired a connection beyond its budget")
	}
	if !errors.Is(err, context.DeadlineExceeded) || db.Stats().WaitCount != waitCount+1 {
		t.Fatalf("expected one waiter for the worker pool: %v %+v", err, db.Stats())
	}
}
