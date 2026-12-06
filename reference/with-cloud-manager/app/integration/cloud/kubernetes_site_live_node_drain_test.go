package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const liveKubernetesDrainDestination = "cmp-k3s-acceptance-target"
const liveDrainWriterFile = "node-drain-writer.json"

func TestAcceptanceLiveKubernetesSiteNodeDrain(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	if fixture.DrainReader == "" && fixture.DrainWriter == "" {
		t.Skip("no dedicated live drain identities configured")
	}
	checkLiveMaintenanceIdentities(t, fixture.Reader.Token, fixture.WriterToken, fixture.NodeReader, fixture.NodeWriter,
		fixture.DrainReader, fixture.DrainWriter)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	waitLiveDeploymentReady(t, reader, 1)
	pods := readLiveDrainPods(t, reader)
	if len(pods) != 1 || pods[0].Node != liveKubernetesNode || !pods[0].Ready {
		t.Fatal("expected one Ready acceptance Pod on the source node")
	}
	original := pods[0]
	config, wires := liveKubernetesResponseLoss(t, fixture.Reader, reader.client.Transport, map[string]string{
		http.MethodPatch: "/api/v1/nodes/" + liveKubernetesNode,
		http.MethodPost:  liveDrainPodsPath + "/" + original.Name + "/eviction",
	})
	releaseFrom := time.Now().UTC().Truncate(time.Microsecond)
	site, nodeWriter, refresh := prepareLiveNodeScheduling(t, config, fixture, liveKubernetesDrainDestination)
	release := startLiveKubernetesRelease(t, &site, liveNodeMaintenanceReleaseBinaryEnv)
	startWorker := func() func() {
		stop := sync.OnceFunc(release.startWorker(t, site))
		t.Cleanup(stop)
		return stop
	}
	drainConfig := fixture.Reader
	drainConfig.Token, drainConfig.ServiceAccount = fixture.DrainReader, fixture.DrainReaderAccount
	policyReader := newLiveKubernetesReader(t, drainConfig)
	waitLiveDrainBudget(t, policyReader, 1, 0)
	nodeWire, evictionWire := wires[http.MethodPatch], wires[http.MethodPost]

	initial := refresh()
	node := provider.NodeDrainTarget{UID: initial.Nodes[0].UID, Name: initial.Nodes[0].Name}
	if initial.Nodes[0].Unschedulable || initial.Nodes[1].Unschedulable {
		t.Fatal("both acceptance nodes must start schedulable")
	}
	forecast := readLiveDrainPreview(t, site, config.IdentityUID, initial.Snapshot, node)
	assertLiveDrainBlocked(t, forecast, original)
	stop := startWorker()
	cordon := runLiveNodeScheduling(t, site, nodeWire, config.IdentityUID, initial, true)
	cordonProof := readLiveNodeSchedulingEvidence(t, site, fixture.GitVersion, cordon, true, nil)
	cordonCapture := release.captureNodeScheduling(t, site, "cordon", cordonProof, nil)

	current := refresh()
	preview := readLiveDrainPreview(t, site, config.IdentityUID, current.Snapshot, node)
	assertLiveDrainBlocked(t, preview, original)
	if !preview.Cordoned || forecast.AfterCordonFingerprint == "" || preview.Fingerprint != forecast.AfterCordonFingerprint {
		t.Fatal("live drain preflight did not match the forecast")
	}
	op := submitLiveDrain(t, site, config.IdentityUID, current.Snapshot, "live-node-drain", preview, original)
	waitNodeDrainStep(t, site.db, op.ID, 1, "pending", 1)
	stop()
	assertLiveDrainDeferral(t, site, reader, evictionWire, op.ID, original)

	changeLiveDeploymentReplicas(t, reader, fixture.WriterToken, 2)
	waitLiveDeploymentReady(t, reader, 2)
	waitLiveDrainBudget(t, policyReader, 2, 1)
	executeLiveDrainRetry(t, site, evictionWire, op.ID, startWorker)
	workload := waitLiveDeploymentReady(t, reader, 2)
	waitLiveDrainBudget(t, policyReader, 2, 1)
	assertLiveDrainRelocated(t, reader, original.UID)
	drainProof := readLiveDrainEvidence(t, site, fixture.GitVersion, op.ID, preview, 2)
	drainCapture := release.captureNodeDrain(t, site, drainProof)
	if drainProof.Lifecycle.Approval.RecordedAt.Before(cordonProof.CheckedAt) {
		t.Fatal("drain approval preceded cordon evidence")
	}

	saveWorkloadProfile(t, site.writerPath, nodeWriter)
	nodeWire.dropNext.Store(true)
	startWorker()
	uncordon := runLiveNodeScheduling(t, site, nodeWire, config.IdentityUID, refresh(), false)
	workloads := operations.NodeRecoveryWorkloads{{WorkloadScaleTarget: workload, Replicas: 2}}
	recovery := readLiveNodeSchedulingEvidence(t, site, fixture.GitVersion, uncordon, false, workloads)
	uncordonCapture := release.captureNodeScheduling(t, site, "uncordon", recovery, workloads)
	if recovery.Lifecycle.Approval.RecordedAt.Before(drainProof.CheckedAt) || recovery.Observation.UID != node.UID ||
		evictionWire.requests.Load() != 2 || nodeWire.requests.Load() != 2 {
		t.Fatal("live maintenance did not preserve the operation order, target and dispatch counts")
	}
	if release.binary != "" {
		release.verifyNodeMaintenance(t, releaseFrom, []liveNodeMaintenanceCapture{cordonCapture, drainCapture, uncordonCapture},
			liveNodeMaintenanceRun{NodePatches: nodeWire.requests.Load(), EvictionPosts: evictionWire.requests.Load(),
				ThrottledEvictions: evictionWire.throttled.Load(), DroppedEvictions: evictionWire.dropped.Load(), Recovery: recovery})
	}
}

func saveLiveNodeDrainProfiles(t *testing.T, profile *cloud.KubernetesSiteProfile, dir string, reader cloud.SiteNodeProfile, fixture liveKubernetesFixture) {
	t.Helper()
	profile.NodeDrainReader = filepath.Join(dir, "node-drain-reader.json")
	profile.NodeDrainWriter = filepath.Join(dir, liveDrainWriterFile)
	reader.Token, reader.ServiceAccount = fixture.DrainReader, fixture.DrainReaderAccount
	saveWorkloadProfile(t, profile.NodeDrainReader, reader)
	reader.Token, reader.ServiceAccount = fixture.DrainWriter, fixture.DrainWriterAccount
	saveWorkloadProfile(t, profile.NodeDrainWriter, cloud.SiteNodeDrainWriterProfile{
		SiteNodeProfile: reader, Nodes: []string{liveKubernetesNode}, Namespaces: []string{liveKubernetesNamespace},
	})
}

func readLiveDrainPreview(t *testing.T, site siteWriteFixture, cluster, snapshot string, target provider.NodeDrainTarget) provider.NodeDrainPreview {
	t.Helper()
	input, err := json.Marshal(operations.NodeDrainPreviewInput{Account: localKubeAccount, Region: localKubeSite,
		AssetID: cluster, Snapshot: snapshot, OwnershipRevision: 3, NodeDrainTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := cloud.RunNodeDrainPreflight(t.Context(), operations.NewStore(site.db), identity.Scope{Tenant: "tenant", Project: "finance"},
		summaryAdmin, site.manifest, bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Preview provider.NodeDrainPreview `json:"preview"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Preview.Node != target || len(report.Preview.Fingerprint) != 64 {
		t.Fatalf("invalid live drain preflight: %v", err)
	}
	return report.Preview
}

func assertLiveDrainBlocked(t *testing.T, preview provider.NodeDrainPreview, original liveDrainPod) {
	t.Helper()
	if preview.OutsideScope != 0 || len(preview.Pods) != 1 {
		t.Fatal("drain plan must contain only the acceptance Pod")
	}
	pod := preview.Pods[0]
	if pod.Namespace != liveKubernetesNamespace || pod.Name != original.Name || pod.UID != original.UID ||
		pod.Disposition != provider.DrainBlocked || pod.Reason != "disruption_budget_exhausted" {
		t.Fatal("live drain preview did not report the exhausted budget of the acceptance Pod")
	}
}

func submitLiveDrain(t *testing.T, site siteWriteFixture, cluster, snapshot, key string, preview provider.NodeDrainPreview,
	original liveDrainPod,
) operations.Operation {
	t.Helper()
	input := operations.NodeDrainInput{Account: localKubeAccount, Region: localKubeSite, AssetID: cluster, Snapshot: snapshot,
		Fingerprint: preview.Fingerprint, NodeDrainTarget: preview.Node,
		Pods: []operations.NodeDrainPodRef{{Namespace: liveKubernetesNamespace, Name: original.Name, UID: original.UID}}}
	op := submitSiteWorkloadOperation(t, site.api, siteDrainPath, key, site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	return op
}

func assertLiveDrainDeferral(t *testing.T, site siteWriteFixture, reader liveKubernetesReader,
	wire *liveKubernetesMutationTraffic, operation string, original liveDrainPod,
) {
	t.Helper()
	var deferred bool
	err := site.db.QueryRowContext(t.Context(), `SELECT status='queued' AND available_at>updated_at FROM cmp_operation_tasks WHERE id=$1`, operation).Scan(&deferred)
	if err != nil || !deferred || wire.requests.Load() != 1 || wire.throttled.Load() != 1 || wire.dropped.Load() != 0 {
		t.Fatalf("Kubernetes 429 did not defer the original eviction: %v", err)
	}
	pods := readLiveDrainPods(t, reader)
	if len(pods) != 1 || pods[0] != original {
		t.Fatal("the budget rejection did not preserve the original Ready Pod")
	}
}

func readLiveDrainEvidence(t *testing.T, site siteWriteFixture, version, operation string, preview provider.NodeDrainPreview, sends int) operations.NodeDrainEvidenceReport {
	t.Helper()
	var output bytes.Buffer
	store := operations.NewStore(site.db)
	err := cloud.RunNodeDrainEvidence(t.Context(), store, identity.Scope{Tenant: "tenant", Project: "shared"},
		summaryAdmin, site.manifest, operation, &output)
	if err == nil || output.Len() != 0 {
		t.Fatal("another project obtained live node drain evidence")
	}
	err = cloud.RunNodeDrainEvidence(t.Context(), store, identity.Scope{Tenant: "tenant", Project: "finance"},
		summaryAdmin, site.manifest, operation, &output)
	if err != nil {
		t.Fatal(err)
	}
	var report operations.NodeDrainEvidenceReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || !report.Passed || report.Plan.Fingerprint != preview.Fingerprint ||
		report.KubernetesGitVersion != version || !report.Lifecycle.Valid(operation) || report.Observation == nil ||
		!report.Observation.Matches(preview.Node) || len(report.Steps) != 1 || report.Steps[0].UID != preview.Pods[0].UID ||
		report.Steps[0].Sends != sends || report.Steps[0].Phase != "absent" {
		t.Fatalf("invalid live node drain evidence: %v", err)
	}
	return report
}
