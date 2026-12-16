package delivery

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledPVCBackupReconcilesBoundSnapshot(t *testing.T) {
	dir := t.TempDir()
	repository := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	profilePath := filepath.Join(dir, "pvc.json")
	schedulePath := filepath.Join(dir, "schedule.json")
	now := time.Date(2026, 12, 16, 0, 15, 0, 0, time.UTC)
	claim := PVCFileClaim{ClusterUID: "cluster-uid", Namespace: "apps", Claim: "data", UID: "claim-uid"}
	profile := PVCFileProfile{Name: "app-data", Repository: repository, Source: claim}
	profile.Kubernetes.IdentityUID = claim.ClusterUID
	writeRepositoryFixtureJSON(t, profilePath, profile)
	schedule := ProtectionSchedule{Name: "nightly", Source: pvcFilesEngine, SourceProfile: profilePath,
		At: "08:00", Timezone: "Asia/Shanghai", Missed: "latest", StatusFile: protectionStatusFixturePath(t, "nightly")}
	writeRepositoryFixtureJSON(t, schedulePath, schedule)
	expected, _, err := ProtectionMonitoringWindow(schedulePath, schedule.Name, schedule.StatusFile, now.Add(-time.Hour), now)
	if err != nil || !expected.Equal(now.Truncate(time.Hour)) {
		t.Fatalf("PVC monitoring window: %v, %v", expected, err)
	}
	payload := []byte("archived workload contents")
	snapshot, err := writeSnapshot(t.Context(), repository, SnapshotManifest{ID: "nightly-20261216", Engine: pvcFilesEngine,
		Source: profile.Name, EngineID: claim.ClusterUID, Database: claim.binding()}, func(dst io.Writer) error {
		_, err := dst.Write(payload)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tick, err := RunProtectionTick(t.Context(), schedulePath, now)
	if err != nil || tick.State != "reused" || tick.Snapshot == nil || *tick.Snapshot != snapshot {
		t.Fatalf("scheduled PVC replay: %+v, %v", tick, err)
	}
	report, err := ReadProtectionStatus(schedule.StatusFile)
	if err != nil || report.LastSuccess == nil || report.LastSuccess.BackupID != snapshot.ID {
		t.Fatalf("scheduled PVC status: %+v, %v", report, err)
	}

	for _, tc := range []struct {
		name   string
		change func(*PVCFileProfile)
	}{
		{"recreated claim", func(p *PVCFileProfile) { p.Source.UID = "new-claim-uid" }},
		{"different cluster", func(p *PVCFileProfile) {
			p.Source.ClusterUID = "other-cluster"
			p.Kubernetes.IdentityUID = p.Source.ClusterUID
		}},
		{"restore profile", func(p *PVCFileProfile) { p.Target = &claim }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := profile
			tc.change(&changed)
			writeRepositoryFixtureJSON(t, profilePath, changed)
			tick, err := RunProtectionTick(t.Context(), schedulePath, now.Add(time.Minute))
			if err == nil || tick.Snapshot != nil {
				t.Fatalf("replay accepted mismatched source: %+v, %v", tick, err)
			}
		})
	}
	writeRepositoryFixtureJSON(t, profilePath, profile)
	payload[0] ^= 1
	if err := os.WriteFile(filepath.Join(repository, snapshot.ID, "payload"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	tick, err = RunProtectionTick(t.Context(), schedulePath, now.Add(2*time.Minute))
	if err == nil || tick.Snapshot != nil {
		t.Fatalf("replay accepted corrupt payload: %+v, %v", tick, err)
	}
}
