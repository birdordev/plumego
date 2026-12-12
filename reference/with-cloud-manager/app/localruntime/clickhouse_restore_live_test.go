package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveClickHouseRestore(t *testing.T) {
	profile := os.Getenv("PLUMEGO_CLICKHOUSE_RESTORE")
	if profile == "" {
		t.Skip("set a profile for disposable ClickHouse restore targets")
	}
	ctx := t.Context()
	plan, err := PlanClickHouseRestore(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	summary, valid := plan.chRestorePlan()
	if !valid || len(summary.Shards) != 2 || summary.Shards[0].Mode != "full" || summary.Shards[1].Mode != "incremental" {
		t.Fatal("fixture requires a full and incremental shard")
	}
	cfg := collectorConfig{ClickHouseRestores: []string{profile}}
	now := time.Now().UTC()
	op := Operation{OperationInput: OperationInput{ID: "restore-first", Plan: plan}, WriteAuthorizedAt: &now}
	revoked := errors.New("approval revoked")
	deny := func(context.Context) error { return revoked }
	if state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, op, true, deny); state != "" || sent || report != nil || !errors.Is(err, revoked) || clickHouseRestoreFailurePhases(err) != "authorization" {
		t.Fatalf("unapproved restore: %q %v %+v %v", state, sent, report, err)
	}
	var private delivery.ClickHouseRestoreProfile
	if err := delivery.DecodeFile(profile, &private); err != nil {
		t.Fatal(err)
	}
	shard := private.Shards[1]
	file, err := os.OpenFile(filepath.Join(shard.Repository, shard.BackupID, "payload"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		}()
		var before [1]byte
		if _, err := file.ReadAt(before[:], 0); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := file.WriteAt(before[:], 0); err != nil {
				t.Fatal(err)
			}
		}()
		if _, err := file.WriteAt([]byte{before[0] ^ 0xff}, 0); err != nil {
			t.Fatal(err)
		}
		if state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, op, true, func(context.Context) error {
			t.Fatal("a corrupt later shard was not detected before the first dispatch")
			return nil
		}); state != "" || sent || report != nil || err == nil || clickHouseRestoreFailurePhases(err) != "artifact" {
			t.Fatalf("corrupt shard: %q %v %+v %v", state, sent, report, err)
		}
	}()
	var calls int
	partial := func(ctx context.Context) error {
		calls++
		if calls <= 2 {
			return nil
		}
		return deny(ctx)
	}
	if state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, op, true, partial); state != "" || !sent || report != nil || calls != 3 || !errors.Is(err, revoked) {
		t.Fatalf("partial restore: %q %v %d %v", state, sent, calls, err)
	}
	if state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, op, false, deny); state != "" || sent || report != nil || err == nil {
		t.Fatalf("observed partial restore: %q %v %+v %v", state, sent, report, err)
	}
	reissued, err := PlanClickHouseRestore(ctx, profile)
	if err != nil || reissued != plan {
		t.Fatalf("matching reapproval failed: %+v %v", reissued, err)
	}
	now = time.Now().UTC()
	second := Operation{OperationInput: OperationInput{ID: "restore-second", Plan: reissued}, WriteAuthorizedAt: &now}
	calls = 0
	state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, second, true, func(context.Context) error {
		calls++
		return nil
	})
	if err != nil || state != "restored" || !sent || report == nil || report.VerifiedShards != 2 || !report.ObjectivesMet || calls != 3 {
		t.Fatalf("approved remainder: %q %v %d %+v %v", state, sent, calls, report, err)
	}
	state, sent, observed, err := clickHouseRestoreOperation(ctx, cfg, second, false, deny)
	if err != nil || state != "restored" || sent || observed == nil || *observed != *report {
		t.Fatalf("read-only reconciliation: %q %v %+v %v", state, sent, observed, err)
	}
}

func TestLiveClickHouseDatabaseRestore(t *testing.T) {
	profile := os.Getenv("PLUMEGO_CLICKHOUSE_RESTORE_DATABASE")
	if profile == "" {
		t.Skip("set a profile for a disposable ClickHouse database restore target")
	}
	ctx := t.Context()
	plan, err := PlanClickHouseRestore(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("database plan: %+v %v", plan, err)
	}
	now := time.Now().UTC()
	cfg := collectorConfig{ClickHouseRestores: []string{profile}}
	op := Operation{OperationInput: OperationInput{ID: "restore-database", Plan: plan}, WriteAuthorizedAt: &now}
	state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, op, true, func(context.Context) error { return nil })
	if err != nil || state != "restored" || !sent || report == nil || report.VerifiedShards != 1 {
		t.Fatalf("database restore: %q %v %+v %v", state, sent, report, err)
	}
	state, sent, observed, err := clickHouseRestoreOperation(ctx, cfg, op, false, nil)
	if err != nil || state != "restored" || sent || observed == nil || *observed != *report {
		t.Fatalf("database readback: %q %v %+v %v", state, sent, observed, err)
	}
}
