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
