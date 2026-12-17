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

func TestLocalRecoveryProtection(t *testing.T) {
	for _, native := range []bool{false, true} {
		for _, failure := range []string{"missing", "replaced", "corrupt"} {
			name := "compose"
			if native {
				name = "native"
			}
			t.Run(name+"/"+failure, func(t *testing.T) {
				root, point := prepareRecoveryBundlePoint(t, native)
				now := time.Now().UTC().Add(30 * 24 * time.Hour)
				policy := SnapshotRepositoryPolicy{Version: 1, RetainDays: 1, RetainLast: 1}
				writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), policy)
				for i, id := range []string{"available", "remove", "pending"} {
					m, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: id, Engine: "website-files", Source: "independent"}, id)
					if err != nil {
						t.Fatal(err)
					}
					m.CreatedAt = now.AddDate(0, 0, -i-2)
					writeRepositoryFixtureJSON(t, filepath.Join(root, id, "manifest.json"), m)
				}
				preview := func() SnapshotRetentionPlan {
					t.Helper()
					p, err := PlanSnapshotRetention(t.Context(), root, now)
					if err != nil {
						t.Fatal(err)
					}
					return p
				}
				baseline := preview()
				if len(baseline.RecoveryProtected) != len(point.Point.artifacts()) || len(baseline.UnresolvedProtected) != 0 || len(baseline.Remove) != 2 {
					t.Fatalf("初始恢复基线错误 %+v", baseline)
				}
				retired := snapshotRetiredPrefix + baseline.Remove[1].ManifestSHA256
				if err := os.Rename(filepath.Join(root, "pending"), filepath.Join(root, retired)); err != nil {
					t.Fatal(err)
				}
				healthy := preview()
				artifact := point.Point.Files
				if native {
					artifact = point.Point.NativeLNMP.Configuration
				}
				id := artifact.Manifest.ID
				path := filepath.Join(root, id, "manifest.json")
				if failure == "corrupt" {
					path = filepath.Join(root, id, "payload")
				}
				original, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				switch failure {
				case "missing":
					err = os.Rename(filepath.Join(root, id), filepath.Join(t.TempDir(), id))
				case "replaced":
					err = os.WriteFile(path, append(slices.Clone(original), '\n'), 0600)
				case "corrupt":
					modified := slices.Clone(original)
					modified[0] ^= 1
					err = os.WriteFile(path, modified, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
				plan := preview()
				want := []SnapshotRetentionPin{{ID: id, ManifestSHA256: artifact.ManifestSHA256}}
				if !slices.Equal(plan.UnresolvedProtected, want) || !slices.Contains(plan.Unverified, id) || plan.SHA256 == healthy.SHA256 {
					t.Fatalf("未发现保护项异常 %+v", plan)
				}
				if _, err := ApplySnapshotRetention(t.Context(), root, healthy.SHA256, now); err == nil {
					t.Fatal("不应接受过期预览")
				}
				result, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now)
				if !errors.Is(err, errLocalProtectionUnverified) || !slices.Equal(result.UnresolvedProtected, want) || len(result.Retired)+len(result.Reclaimed) != 0 {
					t.Fatalf("回收未阻断 %+v %v", result, err)
				}
				for _, entry := range []string{retired, "remove"} {
					if _, err := os.Stat(filepath.Join(root, entry, "payload")); err != nil {
						t.Fatal(err)
					}
				}
				if failure == "missing" {
					return
				}
				if err := os.WriteFile(path, original, 0600); err != nil {
					t.Fatal(err)
				}
				result, err = ApplySnapshotRetention(t.Context(), root, preview().SHA256, now)
				if err != nil || len(result.Reclaimed) != 2 {
					t.Fatalf("修复后未恢复回收 %+v %v", result, err)
				}
			})
		}
	}
}

func TestStrictManualProtection(t *testing.T) {
	policy := SnapshotRepositoryPolicy{Version: 1, RetainDays: 2, RetainLast: 1, RequireVerifiedProtection: true, Protected: []SnapshotRetentionPin{{ID: "missing", ManifestSHA256: sum([]byte("test"))}}}
	root := privateRepositoryFixture(t, policy)
	now := time.Now().UTC()
	plan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Equal(plan.UnresolvedProtected, policy.Protected) {
		t.Fatalf("严格保护未启用 %+v %v", plan, err)
	}
	if _, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now); !errors.Is(err, errLocalProtectionUnverified) {
		t.Fatalf("未阻断 %v", err)
	}
	policy.RetainDays = 0
	policy.Protected = nil
	writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), policy)
	if _, err := InspectSnapshotRepository(t.Context(), root); err == nil {
		t.Fatal("未启用保留策略时不能启用严格保护")
	}
}

func TestProjectDataProtectionDigest(t *testing.T) {
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, RetainDays: 1, RetainLast: 1})
	repo, err := openRecoveryRepository(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	evidence := ProjectDataBackupEvidence{ID: ProjectDataSnapshotID("release"), ManifestSHA256: sum([]byte("approved")), PayloadSHA256: sum([]byte("payload")), Bytes: 7}
	if err := errors.Join(repo.pinProjectData(evidence), repo.closeChecked()); err != nil {
		t.Fatal(err)
	}
	expected := []SnapshotRetentionPin{{ID: evidence.ID, ManifestSHA256: evidence.ManifestSHA256}}
	plan, err := PlanSnapshotRetention(t.Context(), root, time.Now())
	if err != nil || !slices.Equal(plan.UnresolvedProtected, expected) || !slices.Equal(plan.RecoveryProtected, expected) {
		t.Fatalf("项目数据保护标记缺失 %+v %v", plan, err)
	}
}

func TestLiveRemoteRecoveryProtection(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("需要本地 rclone")
	}
	for _, backend := range []string{"webdav", "sftp", "s3"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			root, point := prepareRecoveryBundlePoint(t, true)
			artifact := point.Point.Files
			expected := []RemoteRetirementRef{{ID: artifact.Manifest.ID, ManifestSHA256: artifact.ManifestSHA256}}
			config := prepareRemoteCatalogServer(t, rclone, backend, dir)
			transfer := SnapshotTransfer{Rclone: rclone, Config: config, Backend: backend, Remote: "encrypted", Prefix: "recovery", Repository: root, RemoteRetention: true}
			profile, policy := filepath.Join(dir, "transfer.json"), filepath.Join(dir, "policy.json")
			writeRepositoryFixtureJSON(t, policy, RemoteRetentionPolicy{RetainDays: 1, RetainLast: 1})
			now := time.Now().UTC()
			publish := func() {
				t.Helper()
				current := transfer
				current.BackupID = artifact.Manifest.ID
				writeRepositoryFixtureJSON(t, profile, current)
				if _, err := TransferSnapshot(ctx, profile); err != nil {
					t.Fatal(err)
				}
				writeRepositoryFixtureJSON(t, profile, transfer)
			}
			path := filepath.Join(root, artifact.Manifest.ID, "manifest.json")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(slices.Clone(original), '\n'), 0600); err != nil {
				t.Fatal(err)
			}
			publish()
			plan, err := PlanRemoteSnapshotRetention(ctx, profile, policy, now)
			if err != nil || !slices.Equal(plan.RepositoryProtected, expected) || !slices.Equal(plan.UnresolvedProtected, expected) {
				t.Fatalf("未检查站外保护 %+v %v", plan, err)
			}
			if _, err := ApplyRemoteSnapshotRetention(ctx, profile, policy, plan.SHA256, now); !errors.Is(err, errRemoteProtectionUnverified) {
				t.Fatalf("同名替代未阻断 %v", err)
			}
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			publish()
			fixed, err := PlanRemoteSnapshotRetention(ctx, profile, policy, now)
			if err != nil || len(fixed.UnresolvedProtected) != 0 || len(fixed.Protected) != 2 || !slices.Equal(fixed.RepositoryProtected, expected) {
				t.Fatalf("原件补齐后未恢复 %+v %v", fixed, err)
			}
		})
	}
}
