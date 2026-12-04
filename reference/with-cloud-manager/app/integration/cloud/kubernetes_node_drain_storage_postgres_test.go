package cloudtest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceKubernetesNodeDrainPersistentStorage(t *testing.T) {
	fixture := &nodeDrainOperationFixture{inventory: siteNodeSchedulingFixture{unschedulable: true}, volumeMode: "local"}
	site, _ := prepareNodeDrainOperation(t, fixture)
	const allow = `{"rules":[{"region":"dev-local","action":"drain-node"}]}`
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allow, http.StatusOK)
	target := provider.NodeDrainTarget{UID: "server-uid", Name: "server-z"}

	local := readNodeDrainOperationPreview(t, site, target)
	if pod := local.Pods[0]; pod.Disposition != provider.DrainBlocked || pod.Reason != "persistent_volume_node_bound" || pod.StorageFingerprint != "" {
		t.Fatalf("K3s 本地卷未阻止预检: %+v", pod)
	}
	rejected := submitSiteWorkloadOperation(t, site.api, siteDrainPath, "node-drain-local-pv", site.version,
		makeNodeDrainStorageTestInput(site, local), http.StatusAccepted)
	approveSiteWorkload(t, site.api, rejected.ID, siteReviewerToken, http.StatusOK)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	if reason := waitWorkloadScale(t, site.db, rejected.ID, "failed"); reason != "node_drain_plan_changed" {
		stop()
		t.Fatalf("已阻塞的本地卷进入了派发: %s", reason)
	}
	stop()
	waitNodeDrainStep(t, site.db, rejected.ID, 1, "pending", 0)

	fixture.mu.Lock()
	fixture.volumeMode = "nfs"
	fixture.mu.Unlock()
	shared := readNodeDrainOperationPreview(t, site, target)
	if pod := shared.Pods[0]; pod.Disposition != provider.DrainEligible || len(pod.StorageFingerprint) != 64 || shared.Fingerprint == local.Fingerprint {
		t.Fatalf("共享卷未形成可批准的绑定摘要: %+v", pod)
	}
	input := makeNodeDrainStorageTestInput(site, shared)
	accepted := submitSiteWorkloadOperation(t, site.api, siteDrainPath, "node-drain-storage-drift", site.version, input, http.StatusAccepted)
	var details operations.Operation
	testsupport.DecodeProjectData(t, scheduleResponse(t, site.api, http.MethodGet, projectBudgetRoot+"/operations/"+accepted.ID,
		summaryAdmin, "", "", http.StatusOK), &details)
	if details.NodeDrainIntent == nil || len(details.NodeDrainIntent.Steps) != 2 ||
		details.NodeDrainIntent.Steps[0].StorageFingerprint != shared.Pods[0].StorageFingerprint {
		t.Fatal("已批准的卷绑定摘要未写入驱逐账本")
	}

	approveSiteWorkload(t, site.api, accepted.ID, siteReviewerToken, http.StatusOK)
	_, err := site.db.ExecContext(t.Context(), `UPDATE cmp_node_drain_steps SET phase='armed',sends=1,last_armed_at=clock_timestamp()
		WHERE operation_id=$1 AND ordinal=1`, accepted.ID)
	var postgres *pgconn.PgError
	if !errors.As(err, &postgres) || postgres.Code != "23514" || !strings.Contains(postgres.Message, "storage-aware worker") {
		t.Fatalf("数据库允许旧 Worker 登记派发: %v", err)
	}

	fixture.mu.Lock()
	fixture.onWriterAnchor = func(_ context.Context, _ int) {
		fixture.volumeMode = "local"
	}
	fixture.mu.Unlock()
	stop = startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	if reason := waitWorkloadScale(t, site.db, accepted.ID, "needs_review"); reason != "node_drain_dispatch_blocked" {
		t.Fatalf("派发前卷变化没有进入待复核: %s", reason)
	}
	waitNodeDrainStep(t, site.db, accepted.ID, 1, "pending", 0)
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.attemptA != 0 || fixture.attemptB != 0 || fixture.writerAnchors == 0 {
		t.Fatalf("预检后存储变化未在出站前拦截: %d/%d 次 POST", fixture.attemptA, fixture.attemptB)
	}
}

func makeNodeDrainStorageTestInput(site siteWriteFixture, preview provider.NodeDrainPreview) operations.NodeDrainInput {
	input := operations.NodeDrainInput{
		Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid", Snapshot: site.snapshot,
		Fingerprint: preview.Fingerprint, NodeDrainTarget: preview.Node,
	}
	for _, pod := range preview.Pods {
		input.Pods = append(input.Pods, operations.NodeDrainPodRef{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID,
			StorageFingerprint: pod.StorageFingerprint})
	}
	return input
}

func (f *nodeDrainOperationFixture) writeDrainClaim(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]string{"name": "app-data", "uid": "claim-uid", "namespace": "allowed", "resourceVersion": "70"},
		"spec":     map[string]string{"volumeName": "fixture-data"}, "status": map[string]string{"phase": "Bound"}})
}

func (f *nodeDrainOperationFixture) writeDrainVolume(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	spec := map[string]any{"claimRef": map[string]string{"namespace": "allowed", "name": "app-data", "uid": "claim-uid"}}
	switch f.volumeMode {
	case "local":
		spec["hostPath"] = map[string]string{"path": "/var/lib/rancher/k3s/storage/private-fixture"}
	case "nfs":
		spec["nfs"] = map[string]string{"server": "192.0.2.53", "path": "/private-exports/fixture"}
	default:
		t.Error("unexpected persistent volume read")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]string{"name": "fixture-data", "uid": "volume-uid", "resourceVersion": "71"},
		"spec":     spec, "status": map[string]string{"phase": "Bound"}})
}
