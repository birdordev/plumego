package dbschema

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
)

func TestCloudReadBudgetAcrossAccountAliasesAndClasses(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	if err := Apply(ctx, db, CloudReadBudgetMigration); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_cloud_read_budgets
		(provider,remote_identity,region,api_class,min_interval_ms) VALUES
		('tencent-cvm','remote-1','*','*',60000),('tencent-cvm','remote-1','region-1','control-read',30000)`); err != nil {
		t.Fatal(err)
	}
	var lease time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()+interval '1 minute'").Scan(&lease); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan cloudReadDecision, 2)
	reserve := func(tenant, account, class string) {
		<-start
		results <- reserveCloudRead(ctx, db, tenant, account, "remote-1", class, lease, sql.NullTime{})
	}
	go reserve("tenant-one", "compute", "control-read")
	go reserve("tenant-two", "finance", "object-read")
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || !first.active || !second.active || first.allowed() == second.allowed() {
		t.Fatalf("shared remote identity did not admit exactly one request: active=%t/%t, retry=%v/%v, errors=%v/%v",
			first.active, second.active, first.retry, second.retry, first.err, second.err)
	}
	if other := reserveCloudRead(ctx, db, "tenant-two", "finance", "remote-2", "object-read", lease, sql.NullTime{}); !other.allowed() {
		t.Fatalf("an unrelated remote identity could not read: %+v", other)
	}
	if _, err := db.ExecContext(ctx, "UPDATE cmp_cloud_read_budgets SET next_at='-infinity'"); err != nil {
		t.Fatal(err)
	}
	laneRetry := lease.Add(2 * time.Minute)
	denied := reserveCloudRead(ctx, db, "tenant-one", "compute", "remote-1", "control-read", lease, sql.NullTime{Time: laneRetry, Valid: true})
	if denied.err != nil || !denied.active || !denied.retry.Valid || !denied.retry.Time.Equal(laneRetry) {
		t.Fatalf("shared budget did not include the lane limit: %+v", denied)
	}
	assertCloudReadBudgetUnused(t, db)
}

func TestCloudReadBudgetRejectsLeaseExpiredWhileWaiting(t *testing.T) {
	db := dbtest.Open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := Apply(ctx, db, CloudReadBudgetMigration); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO cmp_cloud_read_budgets(provider,min_interval_ms) VALUES ('tencent-cvm',1000)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT 1 FROM cmp_cloud_read_budgets FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	worker, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = worker.Close() }()
	var pid int
	var lease time.Time
	if err := worker.QueryRowContext(ctx, "SELECT pg_backend_pid(),clock_timestamp()+interval '2 seconds'").Scan(&pid, &lease); err != nil {
		t.Fatal(err)
	}
	result := make(chan cloudReadDecision, 1)
	go func() {
		result <- reserveCloudRead(ctx, worker, "tenant", "account", "remote-1", "identity", lease, sql.NullTime{})
	}()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		var waiting bool
		if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case early := <-result:
			t.Fatalf("reservation did not wait for a budget lock: %+v", early)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-poll.C:
		}
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_sleep(GREATEST(extract(epoch FROM $1::timestamptz-clock_timestamp()),0)+0.01)", lease); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if out := <-result; out.err != nil || out.active {
		t.Fatalf("expired lease check after the budget lock: active=%t, error=%v", out.active, out.err)
	}
	assertCloudReadBudgetUnused(t, db)
}

type cloudReadDecision struct {
	active  bool
	retry   sql.NullTime
	checked time.Time
	err     error
}

func (d cloudReadDecision) allowed() bool {
	return d.err == nil && d.active && !d.retry.Valid
}

func reserveCloudRead(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tenant, account, remote, class string, lease time.Time, laneRetry sql.NullTime) cloudReadDecision {
	var out cloudReadDecision
	out.err = db.QueryRowContext(ctx, "SELECT * FROM cmp_reserve_cloud_read('tencent-cvm',$1,$2,$3,'region-1',$4,$5,$6)",
		tenant, account, remote, class, lease, laneRetry).Scan(&out.active, &out.retry, &out.checked)
	return out
}

func assertCloudReadBudgetUnused(t *testing.T, db *sql.DB) {
	t.Helper()
	var advanced int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_cloud_read_budgets WHERE isfinite(next_at)").Scan(&advanced); err != nil || advanced != 0 {
		t.Fatalf("a rejected read consumed shared capacity: %d %v", advanced, err)
	}
}
