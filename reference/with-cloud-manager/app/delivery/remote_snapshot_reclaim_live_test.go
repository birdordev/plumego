//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// 仅在测试仓库的删除边界注入故障，其余读写走实际加密 WebDAV。
func TestLiveRemoteReclaimReceipts(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("需要指定 PLUMEGO_SNAPSHOT_RCLONE")
	}
	ctx := t.Context()
	dir := t.TempDir()
	config := prepareRemoteCatalogServer(t, rclone, "webdav", dir)
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	if err := os.Symlink(rclone, filepath.Join(dir, "real")); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "rclone")
	script := `#!/bin/sh
set -eu
if [ "$7" = deletefile ]; then
  case "$8" in
    */manifest.json)
      "$HOME/real" "$@"
      mv "$HOME/next.json" "$HOME/policy.json"
      exit 0 ;;
    */payload)
      "$HOME/real" "$@"
      exit 5 ;;
    */retirement.json)
      if [ ! -f "$HOME/retry" ]; then exit 0; fi
      "$HOME/real" "$@"
      exit 5 ;;
  esac
fi
exec "$HOME/real" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "transfer.json")
	policyFile := filepath.Join(dir, "policy.json")
	tr := SnapshotTransfer{Rclone: wrapper, Config: config, Backend: "webdav", Remote: "encrypted", Prefix: "reclaim", Repository: root, RemoteRetention: true}
	now := time.Now().UTC()
	var ref RemoteRetirementRef
	for i, id := range []string{"recent", "expired"} {
		meta, err := createRepositoryFixture(ctx, root, SnapshotManifest{ID: id, Engine: "website-files", Source: "demo"}, id)
		if err != nil {
			t.Fatal(err)
		}
		meta.CreatedAt = now.AddDate(0, 0, -7*i)
		writeRepositoryFixtureJSON(t, filepath.Join(root, id, "manifest.json"), meta)
		upload := tr
		upload.BackupID = id
		writeRepositoryFixtureJSON(t, profile, upload)
		receipt, err := TransferSnapshot(ctx, profile)
		if err != nil {
			t.Fatal(err)
		}
		ref = RemoteRetirementRef{ID: id, ManifestSHA256: receipt.ManifestSHA256}
	}
	writeRepositoryFixtureJSON(t, profile, tr)
	policy := RemoteRetentionPolicy{RetainDays: 1, RetainLast: 1}
	writeRepositoryFixtureJSON(t, policyFile, policy)
	pin := policy
	pin.Protected = []RemoteRetirementRef{ref}
	writeRepositoryFixtureJSON(t, filepath.Join(dir, "next.json"), pin)
	preview := func() RemoteRetentionPlan {
		t.Helper()
		plan, err := PlanRemoteSnapshotRetention(ctx, profile, policyFile, now)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	apply := func(expected error) RemoteRetentionResult {
		t.Helper()
		plan := preview()
		result, err := ApplyRemoteSnapshotRetention(ctx, profile, policyFile, plan.SHA256, now)
		if !errors.Is(err, expected) || expected != nil && len(result.Reclaimed) != 0 {
			t.Fatalf("回收状态不符 %+v %v", result, err)
		}
		return result
	}
	apply(errRemoteRetentionStale)
	apply(errRemoteProtectionUnverified)
	check := func(want remoteSnapshotObjects) {
		t.Helper()
		objects, err := tr.listRemoteObjects(ctx, true)
		if err != nil || objects[remoteSnapshotKey{ref.ID, ref.ManifestSHA256}] != want {
			t.Fatalf("站外状态不符 %+v %v", objects, err)
		}
	}
	check(remoteSnapshotObjects{payload: true, retirement: true})
	writeRepositoryFixtureJSON(t, policyFile, policy)
	interrupted := apply(errRemoteRetirementPending)
	check(remoteSnapshotObjects{retirement: true})
	if !slices.Equal(interrupted.Reconciled, []RemoteDeleteReconciliation{{ref, "payload"}}) {
		t.Fatalf("载荷回执未对账 %+v", interrupted)
	}
	if err := os.WriteFile(filepath.Join(dir, "retry"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	done := apply(nil)
	if !slices.Equal(done.Reclaimed, []RemoteRetirementRef{ref}) ||
		!slices.Equal(done.Reconciled, []RemoteDeleteReconciliation{{ref, remoteRetirementFile}}) {
		t.Fatalf("最终对账不符 %+v", done)
	}
	check(remoteSnapshotObjects{})
	final := preview()
	if len(final.Protected) != 1 || final.Protected[0].ID != "recent" || len(final.Pending) != 0 {
		t.Fatalf("有效恢复点受影响 %+v", final)
	}
}

func TestRemoteRetentionRechecksProtection(t *testing.T) {
	dir := t.TempDir()
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	repo, err := openSnapshotRepository(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.closeChecked(); err != nil {
			t.Error(err)
		}
	})
	s := remoteRetentionSession{repo: repo, profileFile: filepath.Join(dir, "transfer.json"), policyFile: filepath.Join(dir, "policy.json"),
		transfer: SnapshotTransfer{Repository: root, Config: filepath.Join(dir, "rclone.conf"), RemoteRetention: true, Prefix: "demo"},
		policy:   RemoteRetentionPolicy{RetainLast: 1, RetainDays: 7}}
	config := []byte("fixture")
	if err := os.WriteFile(s.transfer.Config, config, 0600); err != nil {
		t.Fatal(err)
	}
	s.transfer.configSHA = sum(config)
	writeRepositoryFixtureJSON(t, s.profileFile, s.transfer)
	writeRepositoryFixtureJSON(t, s.policyFile, s.policy)
	check := func(expected error) {
		t.Helper()
		if err := s.checkConfig(); !errors.Is(err, expected) {
			t.Fatalf("策略复核不符 %v", err)
		}
	}
	check(nil)
	changed := s.transfer
	changed.RemoteRetention = false
	writeRepositoryFixtureJSON(t, s.profileFile, changed)
	check(errRemoteRetentionStale)
	writeRepositoryFixtureJSON(t, s.profileFile, s.transfer)
	writeRepositoryFixtureJSON(t, s.policyFile, RemoteRetentionPolicy{RetainLast: 2, RetainDays: 7})
	check(errRemoteRetentionStale)
	writeRepositoryFixtureJSON(t, s.policyFile, s.policy)
	check(nil)
	writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), SnapshotRepositoryPolicy{Version: 1, RetainDays: 7, RetainLast: 1,
		Protected: []SnapshotRetentionPin{{ID: "point", ManifestSHA256: sum(config)}}})
	check(errRemoteRetentionStale)
	writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), SnapshotRepositoryPolicy{Version: 1})
	check(nil)
	if err := os.Remove(s.policyFile); err != nil {
		t.Fatal(err)
	}
	if err := s.checkConfig(); err == nil {
		t.Fatal("策略文件消失后未停止回收")
	}
}
