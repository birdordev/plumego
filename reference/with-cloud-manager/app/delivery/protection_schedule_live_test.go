//go:build linux || darwin

package delivery

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveScheduledSnapshotReconcilesRemotePublication(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("set PLUMEGO_SNAPSHOT_RCLONE to an absolute rclone binary path")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			testScheduledRemotePublication(t, rclone, backend)
		})
	}
}

func testScheduledRemotePublication(t *testing.T, rclone, backend string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	sourceFile := filepath.Join(source, "index.html")
	if err := os.WriteFile(sourceFile, []byte("initial backup contents"), 0600); err != nil {
		t.Fatal(err)
	}
	repository := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	config := prepareRemoteCatalogServer(t, rclone, backend, dir)
	transferFile, sourceFileProfile, scheduleFile := filepath.Join(dir, "transfer.json"), filepath.Join(dir, "source.json"), filepath.Join(dir, "schedule.json")
	transfer := SnapshotTransfer{Repository: repository, Rclone: rclone, Config: config, Remote: "encrypted",
		Backend: backend, Prefix: "scheduled", RemoteRetention: true}
	writeRepositoryFixtureJSON(t, transferFile, transfer)
	writeRepositoryFixtureJSON(t, sourceFileProfile, FilesBackupProfile{Name: "site", BackupID: "configured", Root: source, Repository: repository})
	writeRepositoryFixtureJSON(t, scheduleFile, ProtectionSchedule{Name: "nightly", Source: "website-files",
		SourceProfile: sourceFileProfile, TransferProfile: transferFile, Timezone: "UTC", At: "06:00", Missed: "latest"})
	now := time.Date(2026, 12, 14, 6, 1, 0, 0, time.UTC)
	initial, err := RunProtectionTick(ctx, scheduleFile, now)
	if err != nil || initial.State != "created" || initial.Remote == nil || initial.Snapshot == nil {
		t.Fatalf("initial scheduled upload: %+v, %v", initial, err)
	}
	if err := os.WriteFile(sourceFile, []byte("edited since first tick"), 0600); err != nil {
		t.Fatal(err)
	}
	transfer.BackupID = initial.Remote.ID
	writeRepositoryFixtureJSON(t, transferFile, transfer)
	digest := initial.Remote.ManifestSHA256
	manifest, _, err := transfer.fetchManifest(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "payload"} {
		if err := transfer.deleteRemoteSnapshotObject(ctx, digest, name); err != nil {
			t.Fatal(err)
		}
		reconciled, err := RunProtectionTick(ctx, scheduleFile, now)
		if err != nil || reconciled.State != "reused" || reconciled.Snapshot == nil || *reconciled.Snapshot != *initial.Snapshot ||
			reconciled.Remote == nil || *reconciled.Remote != *initial.Remote {
			t.Fatalf("same-slot repair of %s changed the original backup: %+v, %v", name, reconciled, err)
		}
		if _, err := VerifyRemoteSnapshot(ctx, transferFile, digest); err != nil {
			t.Fatalf("reconciled remote copy failed verification after losing %s: %v", name, err)
		}
	}
	if err := transfer.publishRetirement(ctx, digest, manifest); err != nil {
		t.Fatal(err)
	}
	if err := transfer.deleteRemoteSnapshotObject(ctx, digest, "manifest.json"); err != nil {
		t.Fatal(err)
	}
	tick, err := RunProtectionTick(ctx, scheduleFile, now)
	if !errors.Is(err, errRemoteRetirementPending) || tick.Remote != nil {
		t.Fatalf("retired publication was republished: %+v, %v", tick, err)
	}
	if err := transfer.deleteRemoteSnapshotObject(ctx, digest, remoteRetirementFile); err != nil {
		t.Fatal(err)
	}
	corrupt := transfer.run(ctx, "rcat", transfer.remotePath(digest, "manifest.json"))
	corrupt.Stdin = bytes.NewBufferString("{}")
	if err := corrupt.Run(); err != nil {
		t.Fatal(err)
	}
	tick, err = RunProtectionTick(ctx, scheduleFile, now)
	if !errors.Is(err, errSnapshotTransfer) || tick.Remote != nil {
		t.Fatalf("corrupt remote manifest was accepted: %+v, %v", tick, err)
	}
	remote, err := transfer.smallOutput(ctx, 64<<10, "cat", transfer.remotePath(digest, "manifest.json"))
	if err != nil || string(remote) != "{}" {
		t.Fatalf("corrupt manifest overwritten: %v", err)
	}
}
