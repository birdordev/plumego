package localruntime

import (
	"context"
	"os"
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
	if state, wrote := kubernetesInstallOperation(ctx, cfg, op, true, nil); state != "" || wrote {
		t.Fatal("missing authorization restored a volume")
	}
	if state, wrote := kubernetesInstallOperation(ctx, cfg, op, false, nil); state != "" || wrote {
		t.Fatal("unauthorized attempt changed the target")
	}
	if _, wrote := kubernetesInstallOperation(ctx, cfg, op, true, func(context.Context) error { return nil }); !wrote {
		t.Fatal("approved restore did not reach the Kubernetes API")
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		state, wrote := kubernetesInstallOperation(ctx, cfg, op, false, nil)
		if wrote {
			t.Fatal("restore observation performed writes")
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
