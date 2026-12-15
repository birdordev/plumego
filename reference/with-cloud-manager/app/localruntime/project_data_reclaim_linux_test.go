package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyProjectDataReclaim(t *testing.T, ctx context.Context, cfg collectorConfig, name, repo, source string,
	proof delivery.ProjectDataBackupEvidence, newer string,
) {
	t.Helper()
	plan, err := delivery.PlanProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, proof.ID, proof.ManifestSHA256)
	if err != nil || plan.Snapshot != proof {
		t.Fatalf("reclamation plan: %+v %v", plan, err)
	}
	if _, err := delivery.ApplyProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, proof.ID, proof.ManifestSHA256,
		digest([]byte("different plan"))); err == nil {
		t.Fatal("reclamation accepted a different digest")
	}
	drift := filepath.Join(source, "temporary-drift")
	if err := os.WriteFile(drift, []byte("unexpected data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := delivery.ApplyProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, proof.ID, proof.ManifestSHA256,
		plan.SHA256); err == nil {
		t.Fatal("reclamation accepted a changed tree")
	}
	if err := os.Remove(drift); err != nil {
		t.Fatal(err)
	}
	at := time.Now().AddDate(0, 0, 10)
	retention, err := delivery.PlanSnapshotRetention(ctx, repo, at)
	if err != nil || len(retention.Remove) != 1 || retention.Remove[0].ID != proof.ID ||
		len(retention.Protected) != 1 || retention.Protected[0].ID != newer {
		t.Fatalf("unapplied plan changed retention: %+v %v", retention, err)
	}
	if cli := os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_CLI"); cli != "" {
		args := []string{"-project-registry", cfg.ProjectRegistry, "-repository", repo, "-name", name, "-id", proof.ID,
			"-manifest-sha256", proof.ManifestSHA256}
		run := func(command string, flags ...string) delivery.ProjectDataReclaimPlan {
			t.Helper()
			out, err := exec.CommandContext(ctx, cli, append([]string{command}, flags...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v %s", command, err, out)
			}
			var result delivery.ProjectDataReclaimPlan
			if err := json.Unmarshal(out, &result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		if result := run("project-data-reclaim-plan", args...); result != plan {
			t.Fatalf("unexpected CLI plan: %+v", result)
		}
		args = append(args, "-project-reclaim-sha256", plan.SHA256)
		if result := run("project-data-reclaim-apply", args...); result != plan {
			t.Fatalf("unexpected CLI result: %+v", result)
		}
	} else if _, err := delivery.ApplyProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, proof.ID, proof.ManifestSHA256, plan.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired directory still exists: %v", err)
	}
	if _, err := delivery.ApplyProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, proof.ID, proof.ManifestSHA256, plan.SHA256); err != nil {
		t.Fatalf("retry of completed reclaim: %v", err)
	}
	if _, err := delivery.ApplySnapshotRetention(ctx, repo, retention.SHA256, at); err == nil {
		t.Fatal("stale retention preview could remove the pinned backup")
	}
	retention, err = delivery.PlanSnapshotRetention(ctx, repo, at)
	if err != nil || len(retention.Remove) != 0 || len(retention.Protected) != 2 {
		t.Fatalf("recovery copy was not pinned: %+v %v", retention, err)
	}
	destination := filepath.Join(filepath.Dir(repo), "post-reclaim-restore")
	if _, err := delivery.StageProjectDataRestore(ctx, repo, name, proof.ID, proof.ManifestSHA256, destination); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(destination, "version"))
	if err != nil || string(body) != "v1" {
		t.Fatalf("recovery copy after reclamation: %q %v", body, err)
	}
	targets, _, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.Name == name && target.Action == delivery.ProjectDataBackup {
			t.Fatal("deleted data still advertised for backup")
		}
	}
}
