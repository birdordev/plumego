package localruntime

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestLiveKubernetesApplicationSnapshotRestore(t *testing.T) {
	path := os.Getenv("CMP_TEST_DELIVERY_PVC_RESTORE")
	if path == "" {
		t.Skip("requires the isolated k3s CSI snapshot restore fixture")
	}
	cfg, err := readCollectorConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 140*time.Second)
	defer cancel()
	session, err := openInstallSession(ctx, cfg, "restored-site", "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer session.close()
	volume := session.profile.Install.Storage
	if session.restore == nil || volume == nil || volume.Snapshot == nil || !session.plan.valid() {
		t.Fatal("missing snapshot binding")
	}
	snapshotUID := volume.Snapshot.UID
	volume.Snapshot.UID = "wrong-uid"
	if _, err := session.readRestoreBinding(ctx); err == nil {
		t.Fatal("a different snapshot UID was accepted")
	}
	volume.Snapshot.UID = snapshotUID
	size := volume.Size
	volume.Size = "1Mi"
	if _, err := session.readRestoreBinding(ctx); err == nil {
		t.Fatal("a smaller target was accepted")
	}
	volume.Size = size
	class := volume.StorageClass
	volume.StorageClass = "local-path"
	if _, err := session.readRestoreBinding(ctx); err == nil {
		t.Fatal("a different storage provisioner was accepted")
	}
	volume.StorageClass = class

	plan, err := PlanKubernetesInstall(ctx, path, "restored-site", "v1")
	if err != nil || plan != session.plan {
		t.Fatalf("snapshot plan changed: %v", err)
	}
	op := Operation{OperationInput: OperationInput{ID: "kube-site-snapshot-restore", Plan: plan}}
	if state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, true, nil); state != "" || wrote || err == nil {
		t.Fatal("missing authorization restored a volume")
	}
	if state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, false, nil); state != "" || wrote || err != nil {
		t.Fatal("unauthorized attempt changed the target")
	}
	if mutate := os.Getenv("CMP_TEST_DELIVERY_PVC_RESTORE_DRIFT"); mutate != "" {
		testLiveKubernetesRestoreDrift(t, ctx, cfg, op, mutate)
		if os.Getenv("CMP_TEST_DELIVERY_PVC_RESTORE_DRIFT_ONLY") == "1" {
			return
		}
	}
	if _, wrote, err := kubernetesInstallOperation(ctx, cfg, op, true, func(context.Context) error { return nil }); !wrote || err != nil {
		t.Fatalf("approved restore did not reach the Kubernetes API: %v", err)
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, false, nil)
		if wrote || err != nil {
			t.Fatalf("restore observation failed or performed writes: %v", err)
		}
		if state == "running" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("restored volume or application did not become ready")
		case <-ticker.C:
		}
	}
}

func testLiveKubernetesRestoreDrift(t *testing.T, ctx context.Context, cfg collectorConfig, op Operation, mutate string) {
	t.Helper()
	var mutated bool
	state, wrote, err := kubernetesInstallOperation(ctx, cfg, op, true, func(ctx context.Context) error {
		output, err := exec.CommandContext(ctx, mutate).CombinedOutput()
		if err != nil {
			t.Fatalf("failed to alter the isolated snapshot: %v (%s)", err, output)
		}
		mutated = true
		return nil
	})
	if !mutated || state != "" || wrote || err == nil || operationFailurePhases(err) != "install_snapshot" {
		t.Fatalf("changed source after approval: state=%q writes=%t err=%v", state, wrote, err)
	}
}
