package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	if state, sent, report, err := clickHouseRestoreOperation(ctx, cfg, op, true, deny); state != "" || sent || report != nil || !errors.Is(err, revoked) || operationFailurePhases(err) != "authorization" {
		t.Fatalf("unapproved restore: %q %v %+v %v", state, sent, report, err)
	}
	var private delivery.ClickHouseRestoreProfile
	if err := delivery.DecodeFile(profile, &private); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("PLUMEGO_CLICKHOUSE_RESTORE_WRITE_DRIFT") == "1" {
		verifyClickHouseRestoreUploadDrift(t, cfg, op, private.Shards[0])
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
		}); state != "" || sent || report != nil || err == nil || operationFailurePhases(err) != "artifact" {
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
	independent := private.Shards[0].Repository != private.Shards[1].Repository
	if independent {
		t.Run("pending repository offline", func(t *testing.T) {
			withdrawClickHouseRestoreRepositories(t, private.Shards[1:])
			if _, err := PlanClickHouseRestore(t.Context(), profile); err == nil {
				t.Fatal("reapproval accepted a missing archive for a pending shard")
			}
			state, _, report, err := clickHouseRestoreOperation(t.Context(), cfg, op, true, func(context.Context) error {
				t.Fatal("the missing archive must stop the next dispatch before authorization")
				return nil
			})
			if err == nil || state != "" || report != nil || operationFailurePhases(err) != "artifact" {
				t.Fatalf("missing archive result: %q %+v %v", state, report, err)
			}
		})
	}
	var second Operation
	var report *delivery.ClickHouseRestoreEvidence
	t.Run("continue pending shards", func(t *testing.T) {
		if independent {
			withdrawClickHouseRestoreRepositories(t, private.Shards[:1])
			console := private
			console.ConsoleRecovery = true
			raw, err := json.Marshal(console)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "console.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			catalog, err := delivery.DescribeClickHouseRestore(path)
			if err != nil || catalog == nil {
				t.Fatalf("enrolled target disappeared when a completed archive went offline: %v", err)
			}
			preview, err := delivery.PrepareConsoleClickHouseRestore(t.Context(), path)
			if err != nil || preview.ConsoleTarget() != *catalog || preview.BindingSHA256 != summary.BindingSHA256 {
				t.Fatalf("console preflight did not verify the pending shard: %+v %v", preview, err)
			}
		}
		reissued, err := PlanClickHouseRestore(t.Context(), profile)
		if err != nil || reissued != plan {
			t.Fatalf("matching reapproval failed: %+v %v", reissued, err)
		}
		now := time.Now().UTC()
		second = Operation{OperationInput: OperationInput{ID: "restore-second", Plan: reissued}, WriteAuthorizedAt: &now}
		calls := 0
		state, sent, observed, err := clickHouseRestoreOperation(t.Context(), cfg, second, true, func(context.Context) error {
			calls++
			return nil
		})
		if err != nil || state != "restored" || !sent || observed == nil || observed.VerifiedShards != 2 || !observed.ObjectivesMet || calls != 3 {
			t.Fatalf("approved remainder: %q %v %d %+v %v", state, sent, calls, observed, err)
		}
		report = observed
	})
	if report == nil {
		return
	}
	t.Run("repositories offline", func(t *testing.T) {
		withdrawClickHouseRestoreRepositories(t, private.Shards)
		if _, err := PlanClickHouseRestore(t.Context(), profile); err == nil {
			t.Fatal("a new plan accepted missing repositories")
		}
		state, sent, observed, err := clickHouseRestoreOperation(t.Context(), cfg, second, false, deny)
		if err != nil || state != "restored" || sent || observed == nil || *observed != *report {
			t.Fatalf("read-only reconciliation without archives: %q %v %+v %v", state, sent, observed, err)
		}
		shard := private.Shards[0]
		table := fmt.Sprintf("`%s`.`%s`", private.TargetDatabase, private.TargetTable)
		displaced := fmt.Sprintf("`%s`.`plumego_readback_displaced`", private.TargetDatabase)
		if err := liveClickHouseRestoreExec(t.Context(), shard, "clickhouse-client", "--query", "RENAME TABLE "+table+" TO "+displaced); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
			defer cancel()
			if err := liveClickHouseRestoreExec(ctx, shard, "clickhouse-client", "--query", "RENAME TABLE "+displaced+" TO "+table); err != nil {
				t.Error(err)
			}
		})
		state, sent, observed, err = clickHouseRestoreOperation(t.Context(), cfg, second, false, deny)
		if err == nil || state != "" || sent || observed != nil || operationFailurePhases(err) != "readback" {
			t.Fatalf("read-only reconciliation accepted a missing restored table: %q %v %+v %v", state, sent, observed, err)
		}
	})
	if os.Getenv("PLUMEGO_CLICKHOUSE_RESTORE_READBACK_DRIFT") == "1" {
		verifyClickHouseRestoreReadbackDrift(t, cfg, second, private, *report)
	}
}

func withdrawClickHouseRestoreRepositories(t *testing.T, shards []delivery.ClickHouseRestoreShard) {
	t.Helper()
	withdrawn := make(map[string]bool, len(shards))
	for _, shard := range shards {
		repository := shard.Repository
		if withdrawn[repository] {
			continue
		}
		offline := repository + ".offline"
		if _, err := os.Lstat(offline); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("repository quarantine path is already in use or unavailable: %v", err)
		}
		if err := os.Rename(repository, offline); err != nil {
			t.Fatal(err)
		}
		withdrawn[repository] = true
		t.Cleanup(func() {
			if err := os.Rename(offline, repository); err != nil {
				t.Error(err)
			}
		})
	}
}

func verifyClickHouseRestoreUploadDrift(t *testing.T, cfg collectorConfig, op Operation, shard delivery.ClickHouseRestoreShard) {
	t.Helper()
	var injected bool
	var grants int
	state, sent, report, err := clickHouseRestoreOperation(t.Context(), cfg, op, true, func(ctx context.Context) error {
		grants++
		if grants != 2 {
			return nil
		}
		err := liveClickHouseRestoreExec(ctx, shard, "/bin/sh", "-ec", `set -- "$1"/plumego-restore-*/full.zip
test "$#" -eq 1 && test -f "$1" && printf 'drift' >> "$1"`, "plumego", shard.BackupPath)
		injected = err == nil
		return err
	})
	if !injected || state != "" || sent || report != nil || err == nil || operationFailurePhases(err) != "artifact" {
		t.Fatalf("changed uploaded archive: %q %v %+v %v", state, sent, report, err)
	}
}

func verifyClickHouseRestoreReadbackDrift(t *testing.T, cfg collectorConfig, op Operation, profile delivery.ClickHouseRestoreProfile, expected delivery.ClickHouseRestoreEvidence) {
	t.Helper()
	shard := profile.Shards[0]
	from := fmt.Sprintf("\x60%s\x60.\x60%s\x60", profile.TargetDatabase, profile.TargetTable)
	to := fmt.Sprintf("\x60%s\x60.\x60plumego_fixture_displaced\x60", profile.TargetDatabase)
	var renamed bool
	state, sent, report, err := clickHouseRestoreOperation(t.Context(), cfg, op, true, func(ctx context.Context) error {
		err := liveClickHouseRestoreExec(ctx, shard, "clickhouse-client", "--query", "RENAME TABLE "+from+" TO "+to)
		renamed = err == nil
		return err
	})
	if renamed {
		if err := liveClickHouseRestoreExec(t.Context(), shard, "clickhouse-client", "--query", "RENAME TABLE "+to+" TO "+from); err != nil {
			t.Fatal(err)
		}
	}
	if !renamed || state != "" || !sent || report != nil || err == nil || operationFailurePhases(err) != "readback" {
		t.Fatalf("changed sample after final authorization: %q %v %+v %v", state, sent, report, err)
	}
	state, sent, observed, err := clickHouseRestoreOperation(t.Context(), cfg, op, false, nil)
	if err != nil || state != "restored" || sent || observed == nil || *observed != expected {
		t.Fatalf("recovered read-only reconciliation: %q %v %+v %v", state, sent, observed, err)
	}
}

func liveClickHouseRestoreExec(ctx context.Context, shard delivery.ClickHouseRestoreShard, args ...string) error {
	target := shard.Target
	command := append([]string{"--host", "unix://" + target.EngineSocket, "exec", "--user", "clickhouse", target.ContainerID}, args...)
	output, err := exec.CommandContext(ctx, target.DockerBinary, command...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("disposable ClickHouse fixture: %w (%s)", err, output)
	}
	return nil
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
