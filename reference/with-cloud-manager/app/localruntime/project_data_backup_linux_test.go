package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyProjectDataBackup(t *testing.T, ctx context.Context, cfg collectorConfig, name, source, endpoint string) OperationPlan {
	t.Helper()
	stagingRoot := filepath.Join(filepath.Dir(filepath.Dir(source)), "backups")
	if err := os.Mkdir(stagingRoot, 0700); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(stagingRoot, "snapshots")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	writeProjectWebJSON(t, filepath.Join(repo, ".snapshot-policy.json"), delivery.SnapshotRepositoryPolicy{
		Version: 1, MaxSnapshots: 2, MaxBytes: 4 << 20, RetainDays: 1, RetainLast: 1,
	})
	hidden := filepath.Join(source, ".application-state")
	if err := os.WriteFile(hidden, []byte{0, 1, 255, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	cfg.ProjectDataBackups = []projectDataBackupProfile{{Project: name, Repository: repo}}
	id := "00000000-0000-4000-8000-000000000089"
	prepare := func(id string) OperationPlan {
		t.Helper()
		targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		for key, target := range targets {
			if target.Name == name && target.Action == delivery.ProjectDataBackup {
				plan, err := prepareProjectDataBackup(ctx, cfg, paths[key], target, id)
				if err != nil {
					t.Fatal(err)
				}
				return *plan
			}
		}
		t.Fatal("missing archived project backup target")
		return OperationPlan{}
	}
	plan := prepare(id)
	op := Operation{OperationInput: OperationInput{ID: id, Plan: plan}}
	deny := errors.New("authorization revoked")
	state, sent, proof, err := projectDataBackupOperation(ctx, cfg, op, true, func(context.Context) error { return deny })
	if state != "" || sent || proof != nil || !errors.Is(err, deny) {
		t.Fatalf("expected revoked authorization: %q %t %+v %v", state, sent, proof, err)
	}
	state, sent, proof, err = projectDataBackupOperation(ctx, cfg, op, true, func(context.Context) error {
		return os.WriteFile(hidden, []byte("changed"), 0600)
	})
	if state != "" || sent || proof != nil || err == nil {
		t.Fatalf("changed tree was backed up: %q %t %+v %v", state, sent, proof, err)
	}
	snapshot := delivery.ProjectDataSnapshotID(id)
	if _, err := os.Stat(filepath.Join(repo, snapshot)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid attempt published a snapshot: %v", err)
	}
	if err := os.WriteFile(hidden, []byte{0, 1, 255, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	follow := filepath.Join(source, "outside")
	if err := os.Symlink(filepath.Dir(source), follow); err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error {
		registry, err := os.Open(cfg.ProjectRegistry)
		if err != nil {
			return err
		}
		err = syscall.Flock(int(registry.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		return errors.Join(err, registry.Close())
	}
	op.Plan = prepare(id)
	if state, _, proof, err := projectDataBackupOperation(ctx, cfg, op, true, allow); state != "" || proof != nil || err == nil {
		t.Fatalf("unsupported symlink crossed the data boundary: %q %+v %v", state, proof, err)
	}
	if err := os.Remove(follow); err != nil {
		t.Fatal(err)
	}
	plan = prepare(id)
	op.Plan = plan
	state, sent, proof, err = projectDataBackupOperation(ctx, cfg, op, true, allow)
	if state != "data_backed_up" || !sent || proof == nil || proof.ID != snapshot || !proof.Valid() || err != nil {
		t.Fatalf("backup result: %q %t %+v %v", state, sent, proof, err)
	}
	if !plan.acceptsReceipt(OperationReceipt{SHA256: plan.SHA256, Status: operationSucceeded, State: state, ProjectDataBackup: proof}) {
		t.Fatal("approved backup evidence was rejected")
	}
	if state, _, _, err := projectDataBackupOperation(ctx, cfg, op, false, nil); state != "" || err != nil {
		t.Fatalf("unauthorized readback: %q %v", state, err)
	}
	now := time.Now()
	op.WriteAuthorizedAt = &now
	if state, sent, observed, err := projectDataBackupOperation(ctx, cfg, op, false, nil); state != "data_backed_up" || sent ||
		observed == nil || *observed != *proof || err != nil {
		t.Fatalf("lost receipt did not reconcile: %q %t %+v %v", state, sent, observed, err)
	}
	destination := filepath.Join(stagingRoot, "restore")
	if _, err := delivery.StageProjectDataRestore(ctx, repo, name, snapshot, digest([]byte("incorrect manifest")), destination); err == nil {
		t.Fatal("incorrect manifest allowed to restore")
	}
	if _, err := delivery.StageProjectDataRestore(ctx, repo, name, snapshot, proof.ManifestSHA256, destination); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{".application-state": string([]byte{0, 1, 255, 3}), "version": "v1"} {
		for _, root := range []string{source, destination} {
			if contents, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(contents) != want {
				t.Fatalf("unexpected data at %s: %q %v", root, contents, err)
			}
		}
	}
	retention, err := delivery.PlanSnapshotRetention(ctx, repo, now.AddDate(0, 0, 10))
	if err != nil || len(retention.Protected) != 1 || retention.Protected[0].ID != snapshot {
		t.Fatalf("retention did not recognize the only recovery copy: %+v %v", retention, err)
	}
	if cli := os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_CLI"); cli != "" {
		dest := filepath.Join(stagingRoot, "cli-restore")
		out, err := exec.CommandContext(ctx, cli, "project-data-restore-stage", "-repository", repo,
			"-name", name, "-id", snapshot, "-manifest-sha256", proof.ManifestSHA256, "-destination", dest).CombinedOutput()
		if err != nil {
			t.Fatalf("restore through site-delivery: %v %s", err, out)
		}
		if body, err := os.ReadFile(filepath.Join(dest, "version")); err != nil || string(body) != "v1" {
			t.Fatalf("site-delivery restore readback: %q %v", body, err)
		}
	}
	payload := filepath.Join(repo, snapshot, "payload")
	bytes, err := os.ReadFile(payload)
	if err != nil || len(bytes) == 0 {
		t.Fatalf("missing staged snapshot payload: %v", err)
	}
	bytes[0] ^= 1
	if err := os.WriteFile(payload, bytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := delivery.StageProjectDataRestore(ctx, repo, name, snapshot, proof.ManifestSHA256,
		filepath.Join(stagingRoot, "corrupt-restore")); err == nil {
		t.Fatal("corrupt backup payload was restored")
	}
	if _, err := delivery.PlanProjectDataReclaim(ctx, cfg.ProjectRegistry, repo, name, snapshot, proof.ManifestSHA256); err == nil {
		t.Fatal("corrupt snapshot authorized reclamation")
	}
	bytes[0] ^= 1
	if err := os.WriteFile(payload, bytes, 0600); err != nil {
		t.Fatal(err)
	}
	newID := "00000000-0000-4000-8000-000000000090"
	newer := Operation{OperationInput: OperationInput{ID: newID, Plan: prepare(newID)}}
	if state, sent, proof, err := projectDataBackupOperation(ctx, cfg, newer, true, allow); state != "data_backed_up" || !sent || proof == nil || err != nil {
		t.Fatalf("newer restore point: %q %t %+v %v", state, sent, proof, err)
	}
	verifyProjectDataReclaim(t, ctx, cfg, name, repo, source, endpoint, *proof, delivery.ProjectDataSnapshotID(newID))
	if export := os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_PROOF"); export != "" {
		writeProjectWebJSON(t, export, proof)
	}
	return plan
}
