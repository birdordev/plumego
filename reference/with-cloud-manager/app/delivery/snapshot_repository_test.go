//go:build linux || darwin

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeRepositoryFixtureJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func privateRepositoryFixture(t *testing.T, policy SnapshotRepositoryPolicy) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), policy)
	return root
}

func createRepositoryFixture(ctx context.Context, root string, meta SnapshotManifest, payload string) (SnapshotManifest, error) {
	return writeSnapshot(ctx, root, meta, func(w io.Writer) error {
		_, err := io.WriteString(w, payload)
		return err
	})
}

func TestSnapshotRepositoryEnforcesPayloadQuotaAndWriterLock(t *testing.T) {
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, MaxBytes: 12, MaxSnapshots: 2})
	create := func(ctx context.Context, id, data string) error {
		_, err := createRepositoryFixture(ctx, root, SnapshotManifest{ID: id, Engine: "website-files", Source: "site"}, data)
		return err
	}
	if err := create(t.Context(), "first", "12345678"); err != nil {
		t.Fatal(err)
	}
	if err := create(t.Context(), "oversized", "12345"); !errors.Is(err, errSnapshotQuota) {
		t.Fatalf("quota failed to reject the overrun: %v", err)
	}
	if err := create(t.Context(), "first", "same-id"); !errors.Is(err, errSnapshotExists) {
		t.Fatalf("duplicate accepted: %v", err)
	}
	repo, err := openSnapshotRepository(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	waitErr := create(ctx, "waiting", "1234")
	if err := repo.closeChecked(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(waitErr, context.DeadlineExceeded) {
		t.Fatalf("concurrent writer did not wait for the repository lock: %v", waitErr)
	}
	if err := create(t.Context(), "fits", "1234"); err != nil {
		t.Fatal(err)
	}
	if err := create(t.Context(), "extra", "1"); !errors.Is(err, errSnapshotQuota) {
		t.Fatalf("full repository accepted an extra snapshot: %v", err)
	}
	usage, err := InspectSnapshotRepository(t.Context(), root)
	if err != nil || usage.Snapshots != 2 || usage.Bytes != 12 || usage.StagedBytes != 0 {
		t.Fatalf("incorrect usage after failed writes: %+v, %v", usage, err)
	}
}

func TestSnapshotRetentionPreservesVerifiedPointsAndRecoversReclaim(t *testing.T) {
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, RetainDays: 2, RetainLast: 1})
	now := time.Now().UTC()
	create := func(id, source string, age int) SnapshotManifest {
		t.Helper()
		meta, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: id, Engine: "website-files", Source: source}, id)
		if err != nil {
			t.Fatal(err)
		}
		meta.CreatedAt = now.AddDate(0, 0, -age)
		writeRepositoryFixtureJSON(t, filepath.Join(root, id, "manifest.json"), meta)
		return meta
	}
	create("old", "alpha", 10)
	create("fallback", "alpha", 6)
	broken := create("broken", "alpha", 0)
	if err := os.WriteFile(filepath.Join(root, broken.ID, "payload"), []byte(strings.Repeat("x", int(broken.Bytes))), 0600); err != nil {
		t.Fatal(err)
	}
	create("independent", "beta", 7)
	plan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || len(plan.Remove) != 1 || plan.Remove[0].ID != "old" || len(plan.Protected) != 2 ||
		!slices.Contains(plan.Unverified, "broken") {
		t.Fatalf("unexpected retention decision: %+v, %v", plan, err)
	}
	create("later", "gamma", 0)
	if _, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now); err == nil {
		t.Fatal("apply accepted a stale plan")
	}
	if _, err := os.Lstat(filepath.Join(root, "old")); err != nil {
		t.Fatal("stale plan affected published snapshot")
	}
	plan, err = PlanSnapshotRetention(t.Context(), root, now)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟进程在获准制品已原子移出可恢复目录后中断。
	tombstone := snapshotRetiredPrefix + plan.Remove[0].ManifestSHA256
	if err := os.Rename(filepath.Join(root, "old"), filepath.Join(root, tombstone)); err != nil {
		t.Fatal(err)
	}
	plan, err = PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Contains(plan.Retired, tombstone) || len(plan.Remove) != 0 {
		t.Fatalf("interrupted reclaim missing: %+v, %v", plan, err)
	}
	applied, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now)
	if err != nil || !slices.Contains(applied.Reclaimed, tombstone) {
		t.Fatalf("reclaim did not finish: %+v, %v", applied, err)
	}
	usage, err := InspectSnapshotRepository(t.Context(), root)
	if err != nil || usage.Snapshots != 4 || usage.RetiredBytes != 0 {
		t.Fatalf("incorrect usage after reclaim: %+v, %v", usage, err)
	}
}

func TestSnapshotRetentionPreservesPanelArchiveCoverage(t *testing.T) {
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, RetainDays: 2, RetainLast: 1})
	now := time.Now().UTC()
	for _, point := range []struct {
		id, archive string
		age         int
	}{
		{id: "old-both", archive: "receipts", age: 9},
		{id: "latest-both", archive: "receipts", age: 8},
		{id: "panel-only", age: 0},
	} {
		meta, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: point.id, Engine: panelSnapshotEngine,
			Source: "site-panel", Database: "panel", AdmissionArchiveDatabase: point.archive}, point.id)
		if err != nil {
			t.Fatal(err)
		}
		meta.CreatedAt = now.AddDate(0, 0, -point.age)
		writeRepositoryFixtureJSON(t, filepath.Join(root, point.id, "manifest.json"), meta)
	}
	plan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || len(plan.Remove) != 1 || plan.Remove[0].ID != "old-both" ||
		len(plan.Protected) != 2 || !slices.ContainsFunc(plan.Protected, func(entry SnapshotRetentionEntry) bool {
		return entry.ID == "latest-both"
	}) {
		t.Fatalf("panel-only point displaced complete archive coverage: %+v, %v", plan, err)
	}
}

func TestSnapshotRetentionPinsProtectApprovedManifests(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	policy := SnapshotRepositoryPolicy{Version: 1, RetainDays: 2, RetainLast: 1}
	root := privateRepositoryFixture(t, policy)
	create := func(id, source string, age int) SnapshotRetentionPin {
		t.Helper()
		meta, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: id, Engine: "postgresql", Source: source}, id)
		if err != nil {
			t.Fatal(err)
		}
		meta.CreatedAt = now.AddDate(0, 0, -age)
		path := filepath.Join(root, id, "manifest.json")
		writeRepositoryFixtureJSON(t, path, meta)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return SnapshotRetentionPin{ID: id, ManifestSHA256: sum(raw)}
	}
	create("recent", "site", 0)
	pinned := create("old-pin", "site", 10)
	create("old-remove", "site", 11)
	mismatched := create("wrong-digest", "other", 8)
	fallback := create("other-fallback", "other", 9)
	retired := create("retired-pin", "site", 12)
	tombstone := snapshotRetiredPrefix + retired.ManifestSHA256
	if err := os.Rename(filepath.Join(root, retired.ID), filepath.Join(root, tombstone)); err != nil {
		t.Fatal(err)
	}
	oldPlan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Contains(oldPlan.Retired, tombstone) {
		t.Fatalf("baseline plan: %+v, %v", oldPlan, err)
	}
	mismatched.ManifestSHA256 = pinned.ManifestSHA256
	policy.Protected = []SnapshotRetentionPin{retired, pinned, mismatched, {ID: "missing", ManifestSHA256: sum([]byte("missing"))}}
	policyPath := filepath.Join(root, snapshotPolicyFile)
	writeRepositoryFixtureJSON(t, policyPath, policy)
	if _, err := ApplySnapshotRetention(t.Context(), root, oldPlan.SHA256, now); err == nil {
		t.Fatal("old approval was accepted after adding pins")
	}
	plan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Equal(retentionIDs(plan.Remove), []string{"old-remove"}) ||
		!slices.Equal(retentionIDs(plan.Protected), []string{"recent", fallback.ID, pinned.ID}) ||
		!slices.Equal(plan.Unverified, []string{"missing", retired.ID, mismatched.ID}) || len(plan.Retired) != 0 {
		t.Fatalf("pinned plan: %+v, %v", plan, err)
	}
	slices.Reverse(policy.Protected)
	writeRepositoryFixtureJSON(t, policyPath, policy)
	result, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now)
	if err != nil || !slices.Equal(result.Retired, []string{"old-remove"}) {
		t.Fatalf("pinned apply: %+v, %v", result, err)
	}
	for _, id := range []string{pinned.ID, mismatched.ID, fallback.ID, tombstone} {
		if _, err := os.Stat(filepath.Join(root, id, "payload")); err != nil {
			t.Fatalf("%s payload: %v", id, err)
		}
	}

	policy.Protected = nil
	writeRepositoryFixtureJSON(t, policyPath, policy)
	plan, err = PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Contains(retentionIDs(plan.Remove), pinned.ID) || !slices.Contains(plan.Retired, tombstone) {
		t.Fatalf("unpinned plan: %+v, %v", plan, err)
	}
	policy.Protected = []SnapshotRetentionPin{pinned, pinned}
	writeRepositoryFixtureJSON(t, policyPath, policy)
	if _, err := PlanSnapshotRetention(t.Context(), root, now); err == nil {
		t.Fatal("duplicate pins were accepted")
	}
}

func TestSnapshotCalendarRetentionReleasesQuotaAndPreservesVerifiedPeriods(t *testing.T) {
	now := time.Date(2027, 1, 11, 0, 20, 0, 0, time.UTC)
	policy := SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 9, RetainDays: 1, RetainLast: 1, RetainWeekly: 2, RetainMonthly: 2}
	root := privateRepositoryFixture(t, policy)
	for _, point := range []struct {
		id, source string
		age        int
	}{
		{"recent", "site", 0}, {"weekly", "site", 4}, {"weekly-older", "site", 6},
		{"previous-week", "site", 9}, {"december", "site", 16}, {"december-older", "site", 20},
		{"november", "site", 50}, {"november-corrupt", "site", 43}, {"different-source", "other", 6},
	} {
		meta, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: point.id, Engine: "website-files", Source: point.source}, point.id)
		if err != nil {
			t.Fatal(err)
		}
		meta.CreatedAt = now.AddDate(0, 0, -point.age)
		writeRepositoryFixtureJSON(t, filepath.Join(root, point.id, "manifest.json"), meta)
	}
	if err := os.WriteFile(filepath.Join(root, "november-corrupt", "payload"), []byte("invalid backup"), 0600); err != nil {
		t.Fatal(err)
	}
	newSnapshot := func() error {
		_, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: "next", Engine: "website-files", Source: "site"}, "next")
		return err
	}
	if err := newSnapshot(); !errors.Is(err, errSnapshotQuota) {
		t.Fatalf("expected count quota before policy application: %v", err)
	}
	plan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Equal(retentionIDs(plan.Remove), []string{"weekly-older", "december-older"}) ||
		!slices.Equal(plan.Unverified, []string{"november-corrupt"}) {
		t.Fatalf("calendar retention plan: %+v, %v", plan, err)
	}
	changed := policy
	changed.RetainWeekly++
	writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), changed)
	if _, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now); err == nil {
		t.Fatal("apply accepted an older calendar policy digest")
	}
	writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), policy)
	result, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now)
	if err != nil || !slices.Equal(result.Retired, []string{"weekly-older", "december-older"}) {
		t.Fatalf("apply calendar retention: %+v, %v", result, err)
	}
	if err := newSnapshot(); err != nil {
		t.Fatalf("freed quota did not admit a new backup: %v", err)
	}
	for _, entry := range plan.Protected {
		meta, payload, err := openSnapshot(root, entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(verifySnapshot(t.Context(), payload, meta), payload.Close()); err != nil {
			t.Fatalf("retained point %s cannot be restored: %v", entry.ID, err)
		}
	}
}

func TestRestoreSnapshotVerificationPreservesCancellation(t *testing.T) {
	for _, engine := range []string{"mysql", "postgresql"} {
		t.Run(engine, func(t *testing.T) {
			root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 2})
			meta := SnapshotManifest{ID: "input", Engine: engine, EngineID: "source-engine", Source: "original", Image: engine + "@sha256:" + strings.Repeat("c", 64), Database: "site"}
			if _, err := createRepositoryFixture(t.Context(), root, meta, "sample"); err != nil {
				t.Fatal(err)
			}
			db := siteDatabase{profile: DatabaseProfile{BackupRoot: root, BackupID: meta.ID}, bundle: ComposeBundle{Application: Application{Name: "isolated", Database: &Database{Image: meta.Image, Name: meta.Database}}}}
			input, invalid := db.postgresStreamInput, errDatabase
			if engine == "mysql" {
				input, invalid = db.mysqlRestoreInput, errMySQLRestoreSnapshot
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			plan, file, id, err := input(ctx)
			if file != nil {
				t.Fatal(errors.Join(errors.New("unexpected open input"), file.Close()))
			}
			if !errors.Is(err, context.Canceled) || !errors.Is(err, invalid) || id != "" || plan != (RestoreIntent{}) {
				t.Fatalf("expected cancellation and snapshot rejection, got %v", err)
			}
		})
	}
}
