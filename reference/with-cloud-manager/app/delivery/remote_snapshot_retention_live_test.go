//go:build linux || darwin

package delivery

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLiveRemoteSnapshotRetention(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("set PLUMEGO_SNAPSHOT_RCLONE to an absolute rclone binary path")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			testLiveRemoteSnapshotRetention(t, rclone, backend)
		})
	}
}

func testLiveRemoteSnapshotRetention(t *testing.T, rclone, backend string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	repository := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	config := prepareRemoteCatalogServer(t, rclone, backend, dir)
	transfer := SnapshotTransfer{Rclone: rclone, Config: config, Backend: backend, Remote: "encrypted",
		Prefix: "retention-drill", Repository: repository, RemoteRetention: true}
	profileFile, policyFile := filepath.Join(dir, "transfer.json"), filepath.Join(dir, "policy.json")
	receipts := make(map[string]SnapshotTransferReceipt)
	const contents = "site restore sample"
	backup := func(id, source string, daysAgo int) {
		t.Helper()
		meta, err := writeSnapshot(ctx, repository, SnapshotManifest{ID: id, Engine: "website-files", Source: source},
			func(out io.Writer) error {
				_, err := io.WriteString(out, contents)
				return err
			})
		if err != nil {
			t.Fatal(err)
		}
		meta.CreatedAt = now.AddDate(0, 0, -daysAgo)
		writeRepositoryFixtureJSON(t, filepath.Join(repository, id, "manifest.json"), meta)
		current := transfer
		current.BackupID = id
		writeRepositoryFixtureJSON(t, profileFile, current)
		receipt, err := TransferSnapshot(ctx, profileFile)
		if err != nil {
			t.Fatal(err)
		}
		receipts[id] = receipt
	}
	backup("recent", "site", 0)
	backup("last-good", "site", 8)
	backup("old", "site", 9)
	backup("interrupted", "site", 10)
	backup("pinned", "site", 11)
	backup("other-site", "other", 12)
	backup("corrupted", "site", 13)
	writeRepositoryFixtureJSON(t, profileFile, transfer)
	writeRepositoryFixtureJSON(t, policyFile, RemoteRetentionPolicy{RetainDays: 7, RetainLast: 2,
		Protected: []RemoteRetirementRef{{ID: "pinned", ManifestSHA256: receipts["pinned"].ManifestSHA256}}})

	corrupt := transfer
	corrupt.BackupID = "corrupted"
	damaged := corrupt.run(ctx, "rcat", corrupt.remotePath(receipts["corrupted"].ManifestSHA256, "payload"))
	damaged.Stdin = strings.NewReader(strings.Repeat("x", len(contents)))
	if err := damaged.Run(); err != nil {
		t.Fatal(err)
	}
	before, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(retentionIDs(before.Remove), []string{"old", "interrupted"}) ||
		!slices.Equal(retentionIDs(before.Protected), []string{"last-good", "other-site", "pinned", "recent"}) ||
		len(before.Unverified) != 1 || before.Unverified[0].ID != "corrupted" {
		t.Fatalf("unexpected retention plan: %+v", before)
	}

	// 本地固定的恢复基线不能被站外保留计划清除，其他前缀的编号不影响当前计划。
	repoPolicyPath := filepath.Join(repository, snapshotPolicyFile)
	pin := RemoteRetirementRef{ID: "old", ManifestSHA256: receipts["old"].ManifestSHA256}
	repoPolicy := SnapshotRepositoryPolicy{Version: 1, RetainDays: 7, RetainLast: 1,
		Protected: []SnapshotRetentionPin{{ID: "other-prefix", ManifestSHA256: pin.ManifestSHA256}, SnapshotRetentionPin(pin)}}
	writeRepositoryFixtureJSON(t, repoPolicyPath, repoPolicy)
	if _, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, before.SHA256, now); !errors.Is(err, errRemoteRetentionStale) {
		t.Fatalf("新增本地保护后旧审批仍可使用：%v", err)
	}
	inherited, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
	if err != nil || !slices.Equal(inherited.RepositoryProtected, []RemoteRetirementRef{pin}) ||
		len(inherited.UnresolvedProtected) != 0 || !slices.Contains(retentionIDs(inherited.Protected), pin.ID) ||
		!slices.Equal(retentionIDs(inherited.Remove), []string{"interrupted"}) {
		t.Fatalf("未正确继承本地保护：%+v，%v", inherited, err)
	}
	repoPolicy.Protected[1].ManifestSHA256 = receipts["recent"].ManifestSHA256
	writeRepositoryFixtureJSON(t, repoPolicyPath, repoPolicy)
	conflict, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
	if err != nil || !slices.Equal(conflict.UnresolvedProtected, []RemoteRetirementRef{RemoteRetirementRef(repoPolicy.Protected[1])}) ||
		slices.Contains(retentionIDs(conflict.Remove), pin.ID) {
		t.Fatalf("同编号异摘要保护失效：%+v，%v", conflict, err)
	}
	if _, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, conflict.SHA256, now); !errors.Is(err, errRemoteProtectionUnverified) {
		t.Fatalf("本地保护摘要未核实时仍允许回收：%v", err)
	}
	writeRepositoryFixtureJSON(t, repoPolicyPath, SnapshotRepositoryPolicy{Version: 1})

	// 同名但摘要不一致、完全缺失和载荷损坏均须阻断整个前缀的回收。
	blocked := func(pins []RemoteRetirementRef) {
		t.Helper()
		policy := before.Policy
		policy.Protected = append(slices.Clone(policy.Protected), pins...)
		writeRepositoryFixtureJSON(t, policyFile, policy)
		preview, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
		if err != nil || !slices.Equal(preview.UnresolvedProtected, pins) {
			t.Fatalf("保护项未正确核对：%v，%v", preview.UnresolvedProtected, err)
		}
		result, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, preview.SHA256, now)
		if !errors.Is(err, errRemoteProtectionUnverified) || len(result.Reclaimed) != 0 {
			t.Fatalf("存在未核实的保护项时仍允许回收：%v，%v", result, err)
		}
		writeRepositoryFixtureJSON(t, policyFile, before.Policy)
	}
	blocked([]RemoteRetirementRef{
		{ID: "corrupted", ManifestSHA256: receipts["corrupted"].ManifestSHA256},
		{ID: "missing", ManifestSHA256: receipts["old"].ManifestSHA256},
		{ID: "old", ManifestSHA256: receipts["recent"].ManifestSHA256},
	})

	originalConfig, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, append(slices.Clone(originalConfig), []byte("\n# verified config changed\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, before.SHA256, now); !errors.Is(err, errRemoteRetentionStale) {
		t.Fatalf("approval was accepted after the rclone configuration changed: %v", err)
	}
	if err := os.WriteFile(config, originalConfig, 0600); err != nil {
		t.Fatal(err)
	}

	interrupted := transfer
	interrupted.BackupID = "interrupted"
	digest := receipts["interrupted"].ManifestSHA256
	manifest, _, err := interrupted.fetchManifest(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := interrupted.publishRetirement(ctx, digest, manifest); err != nil {
		t.Fatal(err)
	}
	blocked([]RemoteRetirementRef{{ID: "interrupted", ManifestSHA256: digest}})
	if err := interrupted.deleteRemoteSnapshotObject(ctx, digest, "manifest.json"); err != nil {
		t.Fatal(err)
	}
	writeRepositoryFixtureJSON(t, profileFile, interrupted)
	if _, err := TransferSnapshot(ctx, profileFile); !errors.Is(err, errRemoteRetirementPending) {
		t.Fatalf("retired snapshot re-upload: %v", err)
	}
	writeRepositoryFixtureJSON(t, profileFile, transfer)
	if _, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, before.SHA256, now); !errors.Is(err, errRemoteRetentionStale) {
		t.Fatalf("stale retention approval: %v", err)
	}
	blocked([]RemoteRetirementRef{{ID: "interrupted", ManifestSHA256: digest}})
	replanned, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
	if err != nil || !slices.Equal(retentionIDs(replanned.Pending), []string{"interrupted"}) ||
		!slices.Equal(retentionIDs(replanned.Remove), []string{"old"}) {
		t.Fatalf("reconciled plan: %+v, %v", replanned, err)
	}
	result, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, replanned.SHA256, now)
	if err != nil || len(result.Reclaimed) != 2 || result.Reclaimed[0].ID != "interrupted" || result.Reclaimed[1].ID != "old" {
		t.Fatalf("retention result: %+v, %v", result, err)
	}
	after, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
	if err != nil || !slices.Equal(after.Protected, before.Protected) || !slices.Equal(after.Unverified, before.Unverified) ||
		len(after.Remove) != 0 || len(after.Pending) != 0 {
		t.Fatalf("unexpected final remote state: %+v, %v", after, err)
	}
	for _, entry := range after.Protected {
		protected := transfer
		protected.BackupID = entry.ID
		writeRepositoryFixtureJSON(t, profileFile, protected)
		if _, err := VerifyRemoteSnapshot(ctx, profileFile, entry.ManifestSHA256); err != nil {
			t.Fatalf("protected restore point %s is unusable: %v", entry.ID, err)
		}
	}

	backup("weekly", "site", 17)
	backup("monthly", "site", 47)
	backup("monthly-older", "site", 50)
	writeRepositoryFixtureJSON(t, profileFile, transfer)
	calendarPolicy := RemoteRetentionPolicy{RetainDays: 7, RetainLast: 2, RetainWeekly: 2, RetainMonthly: 2,
		Protected: []RemoteRetirementRef{{ID: "pinned", ManifestSHA256: receipts["pinned"].ManifestSHA256}}}
	writeRepositoryFixtureJSON(t, policyFile, calendarPolicy)
	calendar, err := PlanRemoteSnapshotRetention(ctx, profileFile, policyFile, now)
	if err != nil || !slices.Equal(retentionIDs(calendar.Remove), []string{"monthly-older"}) ||
		!slices.Equal(retentionIDs(calendar.Protected), []string{"last-good", "monthly", "other-site", "pinned", "recent", "weekly"}) {
		t.Fatalf("calendar retention: %+v, %v", calendar, err)
	}
	calendarPolicy.RetainMonthly = 1
	writeRepositoryFixtureJSON(t, policyFile, calendarPolicy)
	if _, err := ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, calendar.SHA256, now); !errors.Is(err, errRemoteRetentionStale) {
		t.Fatalf("remote policy change did not invalidate the approval: %v", err)
	}
	calendarPolicy.RetainMonthly = 2
	writeRepositoryFixtureJSON(t, policyFile, calendarPolicy)
	result, err = ApplyRemoteSnapshotRetention(ctx, profileFile, policyFile, calendar.SHA256, now)
	if err != nil || !slices.Equal(result.Reclaimed, []RemoteRetirementRef{{ID: "monthly-older", ManifestSHA256: receipts["monthly-older"].ManifestSHA256}}) {
		t.Fatalf("remote calendar reclaim: %+v, %v", result, err)
	}
	for _, id := range []string{"weekly", "monthly"} {
		protected := transfer
		protected.BackupID = id
		writeRepositoryFixtureJSON(t, profileFile, protected)
		if _, err := VerifyRemoteSnapshot(ctx, profileFile, receipts[id].ManifestSHA256); err != nil {
			t.Fatalf("retained period %s cannot be restored: %v", id, err)
		}
	}
}

func retentionIDs(entries []SnapshotRetentionEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	return ids
}
