//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type bundleScheduleFixture struct {
	repository string
	profile    string
	config     string
	source     siteRecoveryProtectionSource
	schedule   ProtectionSchedule
	point      SiteRecoveryReceipt
	slot       time.Time
}

func newBundleScheduleFixture(t *testing.T, native bool) bundleScheduleFixture {
	t.Helper()
	repository, point := prepareRecoveryBundlePoint(t, native)
	dir := t.TempDir()
	slot := point.Point.WindowEnd.UTC().Truncate(time.Minute).Add(2 * time.Minute)
	source := siteRecoveryProtectionSource{Repository: repository, Site: point.Point.bundleSource(), Mode: "compose",
		SourceIdentity: point.Point.Database.Manifest.EngineID, MaxAgeMinutes: 10}
	if native {
		source.Mode = NativeRecoveryDrillMode
		source.SourceIdentity = point.Point.NativeLNMP.HostSHA256
	}
	profile := filepath.Join(dir, "source.json")
	schedule := ProtectionSchedule{Name: "site-daily", Timezone: "UTC", At: slot.Format("15:04"), Missed: "latest",
		Source: siteRecoveryBundleEngine, SourceProfile: profile}
	config := filepath.Join(dir, "schedule.json")
	fixtureJSON(t, profile, source)
	fixtureJSON(t, config, schedule)
	return bundleScheduleFixture{repository, profile, config, source, schedule, point, slot}
}

func (f bundleScheduleFixture) recordPoint(t *testing.T, name string, end time.Time) SiteRecoveryReceipt {
	t.Helper()
	repo, err := openRecoveryRepository(t.Context(), f.repository)
	if err != nil {
		t.Fatal(err)
	}
	point := f.point.Point
	point.ID, point.WindowEnd = name, end
	receipt, err := repo.recordRecoveryPoint(t.Context(), point)
	if err := errors.Join(err, repo.closeChecked()); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestScheduledSiteRecoveryBundlePinsSelectionForSlot(t *testing.T) {
	for _, mode := range []string{"compose", NativeRecoveryDrillMode} {
		t.Run(mode, func(t *testing.T) {
			f := newBundleScheduleFixture(t, mode == NativeRecoveryDrillMode)
			cut := f.slot.Add(-2 * time.Second)
			selected := f.recordPoint(t, "selected", cut)
			f.recordPoint(t, "after-cutoff", f.slot.Add(time.Second))
			tick, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			checkScheduledRecoveryPoint(t, tick, "created", selected)
			if _, err := RetireSiteRecoveryPoint(t.Context(), f.repository, selected.Point.ID, selected.SHA256); err != nil {
				t.Fatal(err)
			}
			f.recordPoint(t, "registered-later", f.slot.Add(-time.Second))
			retry, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(2*time.Minute))
			if err != nil || retry.Snapshot == nil || *retry.Snapshot != *tick.Snapshot {
				t.Fatalf("retry changed the bundle: %+v %v", retry, err)
			}
			checkScheduledRecoveryPoint(t, retry, "reused", selected)

			wrongHost := f.source
			wrongHost.SourceIdentity = "different-engine"
			if mode == NativeRecoveryDrillMode {
				wrongHost.SourceIdentity = sum([]byte("different host"))
			}
			fixtureJSON(t, f.profile, wrongHost)
			if rejected, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(2*time.Minute)); !errors.Is(err, errSiteRecoverySchedule) ||
				rejected.Snapshot != nil || rejected.Remote != nil || rejected.RecoveryPoint != nil {
				t.Fatalf("accepted an existing bundle from another source: %+v %v", rejected, err)
			}
			fixtureJSON(t, f.profile, f.source)
			if _, err := RunProtectionTick(t.Context(), f.config, f.slot.Add(24*time.Hour)); !errors.Is(err, errNoScheduledRecoveryPoint) {
				t.Fatalf("accepted a stale point for a new slot: %v", err)
			}
		})
	}
}

func checkScheduledRecoveryPoint(t *testing.T, tick ProtectionTick, state string, point SiteRecoveryReceipt) {
	t.Helper()
	if tick.State != state || tick.Snapshot == nil || tick.Snapshot.Engine != siteRecoveryBundleEngine ||
		tick.RecoveryPoint == nil || tick.RecoveryPoint.ID != point.Point.ID || tick.RecoveryPoint.SHA256 != point.SHA256 ||
		!tick.RecoveryPoint.WindowStart.Equal(point.Point.WindowStart) || !tick.RecoveryPoint.WindowEnd.Equal(point.Point.WindowEnd) {
		t.Fatalf("unexpected scheduled site recovery point: %+v", tick)
	}
}

func TestLiveScheduledSiteRecoveryBundle(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("set PLUMEGO_SNAPSHOT_RCLONE to an absolute rclone binary path")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			testScheduledSiteRecoveryBundle(t, rclone, backend)
		})
	}
}

func testScheduledSiteRecoveryBundle(t *testing.T, rclone, backend string) {
	t.Helper()
	ctx := t.Context()
	f := newBundleScheduleFixture(t, backend == "sftp")
	dir := t.TempDir()
	config := prepareRemoteCatalogServer(t, rclone, backend, dir)
	remote := SnapshotTransfer{Repository: f.repository, Backend: backend, Rclone: rclone, Config: config,
		Remote: "encrypted", Prefix: "scheduled-site-recovery", RemoteRetention: true}
	f.schedule.TransferProfile = filepath.Join(dir, "transfer.json")
	f.schedule.StatusFile = protectionStatusFixturePath(t, f.schedule.Name)
	fixtureJSON(t, f.schedule.TransferProfile, remote)
	fixtureJSON(t, f.config, f.schedule)
	tick, err := RunProtectionTick(ctx, f.config, f.slot.Add(time.Minute))
	if err != nil || tick.Remote == nil {
		t.Fatalf("initial transfer: %+v %v", tick, err)
	}
	checkScheduledRecoveryPoint(t, tick, "created", f.point)
	remote.BackupID = tick.Snapshot.ID
	digest := tick.Remote.ManifestSHA256
	if _, err := RetireSiteRecoveryPoint(ctx, f.repository, f.point.Point.ID, f.point.SHA256); err != nil {
		t.Fatal(err)
	}
	if err := remote.deleteRemoteSnapshotObject(ctx, digest, "payload"); err != nil {
		t.Fatal(err)
	}
	retry, err := RunProtectionTick(ctx, f.config, f.slot.Add(2*time.Minute))
	if err != nil || retry.Remote == nil || *retry.Remote != *tick.Remote {
		t.Fatalf("repair changed the recovered point: %+v %v", retry, err)
	}
	checkScheduledRecoveryPoint(t, retry, "reused", f.point)
	manifest, _, err := remote.fetchManifest(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.publishRetirement(ctx, digest, manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := RunProtectionTick(ctx, f.config, f.slot.Add(3*time.Minute)); !errors.Is(err, errRemoteRetirementPending) {
		t.Fatalf("expected remote status failure: %v", err)
	}
	failed, err := ReadProtectionStatus(f.schedule.StatusFile)
	if err != nil || failed.Current.State != protectionRemoteFailed || failed.Current.BackupID != tick.Snapshot.ID ||
		failed.Current.RecoveryPoint == nil || failed.LastSuccess == nil || failed.LastSuccess.RemoteSHA256 != digest {
		t.Fatalf("remote failure lost local or last remote evidence: %+v %v", failed, err)
	}
	if err := remote.deleteRemoteSnapshotObject(ctx, digest, remoteRetirementFile); err != nil {
		t.Fatal(err)
	}
	if _, err := RunProtectionTick(ctx, f.config, f.slot.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	recovered, err := ReadProtectionStatus(f.schedule.StatusFile)
	if err != nil || recovered.Current.State != protectionComplete || recovered.LastSuccess == nil ||
		recovered.LastSuccess.RemoteSHA256 != digest {
		t.Fatalf("successful retry did not clear failure: %+v %v", recovered, err)
	}
	remote.Repository = privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	fixtureJSON(t, f.schedule.TransferProfile, remote)
	if _, err := FetchSnapshot(ctx, f.schedule.TransferProfile, digest); err != nil {
		t.Fatal(err)
	}
	point, err := ImportSiteRecoveryBundle(ctx, remote.Repository, remote.BackupID, digest)
	if err != nil || point.SHA256 != f.point.SHA256 {
		t.Fatalf("scheduled bundle could not rebuild the original point: %+v %v", point, err)
	}
	if _, err := VerifySiteRecoveryPoint(ctx, remote.Repository, point.Point.ID, point.SHA256); err != nil {
		t.Fatal(err)
	}
}
