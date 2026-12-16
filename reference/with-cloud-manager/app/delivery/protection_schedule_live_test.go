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
	schedule := ProtectionSchedule{Name: "nightly", Source: "website-files", StatusFile: protectionStatusFixturePath(t, "nightly"),
		SourceProfile: sourceFileProfile, TransferProfile: transferFile, Timezone: "UTC", At: "06:00", Missed: "latest"}
	writeRepositoryFixtureJSON(t, scheduleFile, schedule)
	now := time.Date(2026, 12, 14, 6, 1, 0, 0, time.UTC)
	initial, err := RunProtectionTick(ctx, scheduleFile, now)
	if err != nil || initial.State != "created" || initial.Remote == nil || initial.Snapshot == nil ||
		initial.RemoteVerification != RemotePayloadVerified {
		t.Fatalf("initial scheduled upload: %+v, %v", initial, err)
	}
	if err := os.WriteFile(sourceFile, []byte("edited since first tick"), 0600); err != nil {
		t.Fatal(err)
	}
	transfer.BackupID = initial.Remote.ID
	writeRepositoryFixtureJSON(t, transferFile, transfer)
	// SFTP can save detected capabilities to the rclone configuration on first use.
	// Reconfirm with the resulting configuration before testing cached receipt replay.
	healthy, err := RunProtectionTick(ctx, scheduleFile, now)
	if err != nil || healthy.Remote == nil || *healthy.Remote != *initial.Remote {
		t.Fatalf("healthy scheduled replay changed the original receipt: %+v, %v", healthy, err)
	}
	digest := initial.Remote.ManifestSHA256
	manifest, meta, err := transfer.fetchManifest(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	corruptPayload := bytes.Repeat([]byte("X"), int(meta.Bytes))
	remotePayload := transfer.remotePath(digest, "payload")
	if err := transfer.deleteRemoteSnapshotObject(ctx, digest, "payload"); err != nil {
		t.Fatal(err)
	}
	corrupt := transfer.run(ctx, "rcat", remotePayload)
	corrupt.Stdin = bytes.NewReader(corruptPayload)
	if err := corrupt.Run(); err != nil {
		t.Fatal(err)
	}
	legacy, err := RunProtectionTick(ctx, scheduleFile, now)
	if err != nil || legacy.Remote == nil || *legacy.Remote != *initial.Remote || legacy.RemoteVerification != RemoteManifestVerified {
		t.Fatalf("existing schedule no longer uses publication reconciliation: %+v, %v", legacy, err)
	}
	abandoned, err := ReadProtectionStatus(schedule.StatusFile)
	if err != nil {
		t.Fatal(err)
	}
	abandoned.Current = ProtectionAttempt{Slot: abandoned.Current.Slot, StartedAt: now.Add(500 * time.Millisecond), State: protectionRunning}
	writeRepositoryFixtureJSON(t, schedule.StatusFile, abandoned)
	failed, err := RunProtectionTick(ctx, scheduleFile, now.Add(time.Second))
	if !errors.Is(err, errSnapshotTransfer) || failed.Remote != nil || failed.Snapshot == nil || *failed.Snapshot != *initial.Snapshot {
		t.Fatalf("interrupted attempt did not require full payload verification: %+v, %v", failed, err)
	}
	report, err := ReadProtectionStatus(schedule.StatusFile)
	if err != nil || report.Current.State != protectionRemoteFailed || report.Current.RemoteSHA256 != "" ||
		report.Current.RemoteVerification != "" || report.LastSuccess == nil || report.LastSuccess.RemoteSHA256 != digest ||
		report.LastSuccess.RemoteVerification != RemoteManifestVerified || report.Current.BackupID != initial.Snapshot.ID ||
		!report.RequireRemoteReadback {
		t.Fatalf("invalid protection status after corrupt remote payload: %+v, %v", report, err)
	}
	schedule.VerifyRemoteOnReplay = false
	writeRepositoryFixtureJSON(t, scheduleFile, schedule)
	failed, err = RunProtectionTick(ctx, scheduleFile, now.Add(2*time.Second))
	if !errors.Is(err, errSnapshotTransfer) || failed.Remote != nil {
		t.Fatalf("lightweight configuration bypassed the same-slot readback requirement: %+v, %v", failed, err)
	}
	unchanged, err := transfer.smallOutput(ctx, meta.Bytes, "cat", remotePayload)
	if err != nil || !bytes.Equal(unchanged, corruptPayload) {
		t.Fatalf("scheduled verification overwrote corrupt payload: %v", err)
	}
	if err := transfer.deleteRemoteSnapshotObject(ctx, digest, "payload"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	recovered, err := RunProtectionTick(ctx, scheduleFile, now)
	if err != nil || recovered.Remote == nil || *recovered.Remote != *initial.Remote || recovered.RemoteVerification != RemotePayloadVerified {
		t.Fatalf("scheduled transfer could not republish the original payload: %+v, %v", recovered, err)
	}
	confirmed, err := RunProtectionTick(ctx, scheduleFile, now)
	if err != nil || confirmed.Remote == nil || *confirmed.Remote != *initial.Remote || confirmed.RemoteVerification != RemotePayloadVerified {
		t.Fatalf("full readback of the repaired payload failed: %+v, %v", confirmed, err)
	}
	report, err = ReadProtectionStatus(schedule.StatusFile)
	if err != nil || report.Current.RemoteVerification != RemotePayloadVerified ||
		report.LastSuccess == nil || report.LastSuccess.RemoteVerification != RemotePayloadVerified || !report.RequireRemoteReadback {
		t.Fatalf("verified payload evidence was lost when recording success: %+v, %v", report, err)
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
	corrupt = transfer.run(ctx, "rcat", transfer.remotePath(digest, "manifest.json"))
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
