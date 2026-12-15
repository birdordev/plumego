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

func verifyProjectDataReclaim(t *testing.T, ctx context.Context, cfg collectorConfig, name, repo, source, endpoint string,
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
	central := os.Getenv("CMP_TEST_PROJECT_DATA_RECLAIM_PLAN")
	if central != "" {
		verifyCentralProjectDataReclaim(t, ctx, cfg, name, repo, source, proof, central)
	} else if cli := os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_CLI"); cli != "" {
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
	if central == "" {
		if _, err := delivery.ApplyProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, proof.ID, proof.ManifestSHA256, plan.SHA256); err != nil {
			t.Fatalf("retry of completed reclaim: %v", err)
		}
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
	verifyApprovedProjectDataRestore(t, ctx, cfg, name, repo, source, endpoint, proof)
}

func verifyCentralProjectDataReclaim(t *testing.T, ctx context.Context, cfg collectorConfig, name, repo, source string,
	proof delivery.ProjectDataBackupEvidence, export string,
) {
	t.Helper()
	targets, _, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, advertised := range targets {
		if advertised.Action == delivery.ProjectDataReclaim {
			t.Fatal("data reclamation advertised before site opt-in")
		}
	}
	cfg.ProjectDataBackups[0].AllowReclaim = true
	targets, _, err = describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var target projectReleaseTarget
	for _, advertised := range targets {
		if advertised.Name == name && advertised.Action == delivery.ProjectDataReclaim {
			target = advertised
			break
		}
	}
	ref := projectDataReclaimSource{Operation: "00000000-0000-4000-8000-000000000089", Snapshot: proof}
	plan, err := prepareProjectDataReclaim(ctx, cfg, repo, target, ref)
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "00000000-0000-4000-8000-000000000091", Plan: *plan}}
	input := projectReleasePreflightInput{ID: op.ID, Profile: target.key(), Generation: target.Generation, DataReclaim: &ref}
	if !input.valid() || !input.matchesCatalogPlan(targets, *plan) {
		t.Fatal("site reclaim plan fails preflight")
	}
	denied := errors.New("authorization revoked")
	state, sent, err := projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error { return denied })
	if !errors.Is(err, denied) || state != "" || sent {
		t.Fatalf("revoked reclaim: %q %t %v", state, sent, err)
	}
	if _, err := os.Stat(filepath.Join(source, "version")); err != nil {
		t.Fatalf("revoked operation modified source: %v", err)
	}
	now := time.Now()
	op.WriteAuthorizedAt = &now
	if state, sent, err := projectReleaseOperation(ctx, cfg, op, false, nil); err != nil || state != projectDataReclaimNotStarted || sent {
		t.Fatalf("observe started an undetached operation: %q %t %v", state, sent, err)
	}
	allow := func(ctx context.Context) error { return ctx.Err() }
	if state, sent, err := projectReleaseOperation(ctx, cfg, op, true, allow); err != nil || state != "data_reclaimed" || !sent {
		t.Fatalf("approved reclaim: %q %t %v", state, sent, err)
	}
	cfg.ProjectDataBackups[0].AllowReclaim = false
	if state, sent, err := projectReleaseOperation(ctx, cfg, op, false, nil); err != nil || state != "data_reclaimed" || sent {
		t.Fatalf("lost receipt was not reconciled: %q %t %v", state, sent, err)
	}
	op.ID = "00000000-0000-4000-8000-000000000092"
	if state, _, err := projectReleaseOperation(ctx, cfg, op, false, nil); err == nil || state != "" {
		t.Fatalf("another operation could read back this result: %q %v", state, err)
	}
	writeProjectWebJSON(t, export, *plan)
}
