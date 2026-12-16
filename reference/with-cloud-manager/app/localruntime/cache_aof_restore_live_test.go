package localruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveCacheAOFRestore(t *testing.T) {
	for _, fixture := range []struct{ name, env string }{
		{"redis-cluster", "PLUMEGO_REDIS_AOF_RESTORE"},
		{"valkey-cluster", "PLUMEGO_VALKEY_AOF_RESTORE"},
		{"standalone", "PLUMEGO_STANDALONE_AOF_RESTORE"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			profile := os.Getenv(fixture.env)
			if profile == "" {
				t.Skip("set a profile for disposable cache restore targets")
			}
			testLiveCacheAOFRestore(t, profile)
		})
	}
}

func testLiveCacheAOFRestore(t *testing.T, profile string) {
	ctx := t.Context()
	plan, err := PlanCacheAOFRestore(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("restore plan: %+v %v", plan, err)
	}
	cfg := collectorConfig{CacheAOFRestores: []string{profile}}
	now := time.Now().UTC()
	first := Operation{OperationInput: OperationInput{ID: "cache-restore-first", Plan: plan}, WriteAuthorizedAt: &now}
	denied := errors.New("site approval revoked")
	if state, sent, receipt, err := cacheAOFOperation(ctx, cfg, first, true, func(context.Context) error { return denied }); state != "" || sent || receipt != nil || !errors.Is(err, denied) {
		t.Fatalf("revoked initial approval: %q %t %+v %v", state, sent, receipt, err)
	}
	var private delivery.CacheAOFApprovalProfile
	if err := delivery.DecodeFile(profile, &private); err != nil {
		t.Fatal(err)
	}
	if private.NetworkID != "" && os.Getenv("PLUMEGO_CACHE_AOF_NETWORK_DRIFT") == "1" {
		verifyCacheAOFNetworkDrift(t, private, cfg, first)
	}
	if len(private.Shards) > 1 {
		shard := private.Shards[len(private.Shards)-1]
		corruptCacheFixture(t, shard, func() {
			state, sent, receipt, err := cacheAOFOperation(ctx, cfg, first, true, func(context.Context) error {
				t.Error("corrupt later shard reached the authorization before a write")
				return nil
			})
			if state != "" || sent || receipt != nil || err == nil || operationFailurePhases(err) != "artifact" {
				t.Fatalf("corrupt later shard: %q %t %+v %v", state, sent, receipt, err)
			}
		})
	}
	grants := 2
	if private.NetworkID != "" {
		// 让首个分片完成加载，然后在下一个分片写入前撤权。
		grants = 3
	}
	calls := 0
	state, sent, receipt, err := cacheAOFOperation(ctx, cfg, first, true, func(context.Context) error {
		calls++
		if calls > grants {
			return denied
		}
		return nil
	})
	if state != "" || !sent || receipt != nil || !errors.Is(err, denied) || calls != grants+1 {
		t.Fatalf("partial restore: %q %t %+v %v calls=%d", state, sent, receipt, err, calls)
	}
	if state, sent, receipt, err := cacheAOFOperation(ctx, cfg, first, false, nil); state != "" || sent || receipt != nil || err == nil {
		t.Fatalf("incomplete readback: %q %t %+v %v", state, sent, receipt, err)
	}
	pendingIndex := 0
	if private.NetworkID != "" {
		pendingIndex = 1
	}
	t.Run("pending archive offline", func(t *testing.T) {
		withdrawCacheAOFArchive(t, private.Shards[pendingIndex])
		if _, err := PlanCacheAOFRestore(t.Context(), profile); err == nil {
			t.Fatal("new approval accepted a missing pending archive")
		}
		state, _, report, err := cacheAOFOperation(t.Context(), cfg, first, true, func(context.Context) error {
			t.Fatal("missing pending archive reached write authorization")
			return denied
		})
		if state != "" || report != nil || err == nil || operationFailurePhases(err) != "artifact" {
			t.Fatalf("missing archive: %q %+v %v", state, report, err)
		}
	})
	var second Operation
	t.Run("continue pending loads", func(t *testing.T) {
		if private.NetworkID != "" {
			withdrawCacheAOFArchive(t, private.Shards[0])
			enrolled := private
			enrolled.ConsoleRecovery = true
			raw, err := json.Marshal(enrolled)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "console.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			catalog, err := delivery.DescribeCacheAOFRecovery(path)
			if err != nil || catalog == nil {
				t.Fatalf("enrollment required an already loaded archive: %v", err)
			}
			preview, err := delivery.PrepareConsoleCacheAOFRestore(t.Context(), path)
			summary, valid := plan.cacheAOFPlan()
			if err != nil || !valid || preview.ConsoleTarget() != *catalog || preview.BindingSHA256 != summary.BindingSHA256 {
				t.Fatalf("console preflight did not preserve the approval binding: %+v %v", preview, err)
			}
		}
		renewed, err := PlanCacheAOFRestore(t.Context(), profile)
		if err != nil || plan != renewed {
			t.Fatalf("reapproval changed the operation fingerprint: %+v %v", renewed, err)
		}
		now := time.Now().UTC()
		second = Operation{OperationInput: OperationInput{ID: "cache-restore-second", Plan: renewed}, WriteAuthorizedAt: &now}
		state, sent, receipt, err = cacheAOFOperation(t.Context(), cfg, second, true, func(context.Context) error { return nil })
		if err != nil || state != "restored" || !sent || receipt == nil || receipt.VerifiedShards != len(private.Shards) || !receipt.ObjectivesMet {
			t.Fatalf("resumed restore: %q %t %+v %v", state, sent, receipt, err)
		}
	})
	if receipt == nil {
		return
	}
	if private.NetworkID != "" && receipt.VerifiedSlots != 16384 {
		t.Fatalf("unverified cluster slots: %+v", receipt)
	}
	if _, ok := second.checkCacheAOFEvidence(OperationReceipt{SHA256: plan.SHA256, State: state, CacheAOFRestore: receipt}, time.Now()); !ok {
		t.Fatal("control plane did not accept genuine cache restore evidence")
	}
	if private.NetworkID == "" && os.Getenv("PLUMEGO_CACHE_AOF_READBACK_DRIFT") == "1" {
		verifyCacheAOFReadbackDrift(t, private, cfg, second)
	}
	t.Run("archives offline", func(t *testing.T) {
		for _, shard := range private.Shards {
			withdrawCacheAOFArchive(t, shard)
		}
		if renewed, err := PlanCacheAOFRestore(t.Context(), profile); err != nil || renewed != plan {
			t.Fatalf("already loaded shards must preserve the plan without archives: %+v %v", renewed, err)
		}
		state, sent, observed, err := cacheAOFOperation(t.Context(), cfg, second, false, func(context.Context) error {
			t.Error("read-only reconciliation requested write authorization")
			return denied
		})
		if err != nil || state != "restored" || sent || observed == nil || *observed != *receipt {
			t.Fatalf("immutable readback without archives: %q %t %+v %v", state, sent, observed, err)
		}
	})
}

func withdrawCacheAOFArchive(t *testing.T, shard delivery.CacheAOFShard) {
	t.Helper()
	offline := shard.Directory + ".offline"
	if _, err := os.Lstat(offline); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive quarantine path is already in use or unavailable: %v", err)
	}
	if err := os.Rename(shard.Directory, offline); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Rename(offline, shard.Directory); err != nil {
			t.Error(err)
		}
	})
}

func verifyCacheAOFReadbackDrift(t *testing.T, profile delivery.CacheAOFApprovalProfile, cfg collectorConfig, op Operation) {
	t.Helper()
	op.ID = "cache-restore-readback-drift"
	key := "fixture-readback-" + rand.Text()
	command := func(ctx context.Context, args ...string) error {
		prefix := []string{"--host", "unix://" + profile.EngineSocket, "exec", profile.Name + "-aof-01", profile.Engine + "-cli", "-e"}
		return exec.CommandContext(ctx, profile.DockerBinary, append(prefix, args...)...).Run()
	}
	var changed bool
	defer func() {
		if changed {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := command(ctx, "DEL", key); err != nil {
				t.Error(err)
			}
		}
	}()
	authorize := func(ctx context.Context) error {
		err := command(ctx, "SET", key, "fixture")
		changed = err == nil
		return err
	}
	state, sent, receipt, err := cacheAOFOperation(t.Context(), cfg, op, true, authorize)
	if state != "" || !sent || receipt != nil || !changed || err == nil || !strings.Contains(err.Error(), "cache AOF key count does not match approval") {
		t.Fatalf("changed data reached receipt publication: state=%q sent=%t changed=%t err=%v", state, sent, changed, err)
	}
}

func verifyCacheAOFNetworkDrift(t *testing.T, profile delivery.CacheAOFApprovalProfile, cfg collectorConfig, op Operation) {
	t.Helper()
	name := "plm-aof-peer-" + strings.ToLower(rand.Text())
	docker := func(ctx context.Context, args ...string) error {
		return exec.CommandContext(ctx, profile.DockerBinary, append([]string{"--host", "unix://" + profile.EngineSocket}, args...)...).Run()
	}
	calls := 0
	var created bool
	defer func() {
		if !created {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := docker(ctx, "container", "rm", "--force", "--volumes", name); err != nil {
			t.Error(err)
		}
	}()
	authorize := func(ctx context.Context) error {
		calls++
		if err := docker(ctx, "container", "create", "--pull=never", "--name", name, "--network", profile.NetworkID,
			"--entrypoint", profile.Engine+"-server", profile.Image, "--bind", "127.0.0.1", "--save", ""); err != nil {
			return err
		}
		created = true
		return docker(ctx, "container", "start", name)
	}
	state, sent, receipt, err := cacheAOFOperation(t.Context(), cfg, op, true, authorize)
	if state != "" || sent || receipt != nil || err == nil || calls != 1 || !strings.Contains(err.Error(), "cache AOF network contains another workload") {
		t.Fatalf("unexpected peer was authorized: state=%q sent=%t calls=%d err=%v", state, sent, calls, err)
	}
}

func corruptCacheFixture(t *testing.T, shard delivery.CacheAOFShard, verify func()) {
	t.Helper()
	for file := range shard.Files {
		if !strings.HasSuffix(file, ".incr.aof") {
			continue
		}
		path := filepath.Join(shard.Directory, file)
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(original) == 0 {
			continue
		}
		broken := append([]byte(nil), original...)
		broken[0] ^= 0xff
		if err := os.WriteFile(path, broken, 0600); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Error(err)
			}
		}()
		verify()
		return
	}
	t.Fatal("fixture does not contain a nonempty incremental AOF")
}
