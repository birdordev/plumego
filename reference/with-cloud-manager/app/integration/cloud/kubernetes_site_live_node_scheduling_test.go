package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const liveKubernetesNode = "cmp-k3s-acceptance-node"

func TestAcceptanceLiveKubernetesSiteNodeScheduling(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	if fixture.NodeReader == "" && fixture.NodeWriter == "" {
		t.Skip("no dedicated live node identities configured")
	}
	checkLiveMaintenanceIdentities(t, fixture.Reader.Token, fixture.WriterToken, fixture.NodeReader, fixture.NodeWriter)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	config, wires := liveKubernetesResponseLoss(t, fixture.Reader, reader.client.Transport, map[string]string{
		http.MethodPatch: "/api/v1/nodes/" + liveKubernetesNode,
	})
	wire := wires[http.MethodPatch]
	site, writer, refresh := prepareLiveNodeScheduling(t, config, fixture)
	initial := refresh()
	if initial.Nodes[0].Unschedulable {
		t.Fatal("acceptance node is already cordoned")
	}
	waitLiveDeploymentReady(t, reader, 1)
	originalPod := liveRestartPodUID(t, reader, liveKubernetesWorkload)
	stopWorker := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stopWorker()

	cordon := runLiveNodeScheduling(t, site, wire, config.IdentityUID, initial, true)
	cordonProof := readLiveNodeSchedulingEvidence(t, site, fixture.GitVersion, cordon, true, nil)
	changeLiveDeploymentReplicas(t, reader, fixture.WriterToken, 2)
	waitLiveSchedulingPods(t, reader, originalPod, false)

	cordoned := refresh()
	if cordoned.Snapshot == initial.Snapshot || cordoned.Nodes[0].UID != initial.Nodes[0].UID || !cordoned.Nodes[0].Unschedulable {
		t.Fatal("node inventory did not publish the cordoned state of the original node")
	}
	saveWorkloadProfile(t, site.writerPath, writer)
	wire.dropNext.Store(true)
	uncordon := runLiveNodeScheduling(t, site, wire, config.IdentityUID, cordoned, false)
	waitLiveSchedulingPods(t, reader, originalPod, true)
	target := waitLiveDeploymentReady(t, reader, 2)
	workloads := operations.NodeRecoveryWorkloads{{WorkloadScaleTarget: target, Replicas: 2}}
	recovery := readLiveNodeSchedulingEvidence(t, site, fixture.GitVersion, uncordon, false, workloads)
	if recovery.Observation.UID != cordonProof.Observation.UID ||
		recovery.Lifecycle.Approval.RecordedAt.Before(cordonProof.CheckedAt) || wire.requests.Load() != 2 || wire.dropped.Load() != 2 {
		t.Fatal("expected ordered evidence and one lost PATCH response for each scheduling change on the same node")
	}
	restored := refresh()
	if restored.Snapshot == cordoned.Snapshot || restored.Nodes[0].UID != initial.Nodes[0].UID || restored.Nodes[0].Unschedulable {
		t.Fatal("node inventory did not publish the restored state of the original node")
	}
	changeLiveDeploymentReplicas(t, reader, fixture.WriterToken, 1)
	waitLiveDeploymentReady(t, reader, 1)
}

func checkLiveMaintenanceIdentities(t *testing.T, tokens ...string) {
	t.Helper()
	slices.Sort(tokens)
	if tokens[0] == "" || len(slices.Compact(tokens)) != len(tokens) {
		t.Fatal("live node maintenance requires distinct nonempty credentials")
	}
}

func prepareLiveNodeScheduling(t *testing.T, config kubernetes.Config, fixture liveKubernetesFixture, additionalNodes ...string) (
	siteWriteFixture, cloud.SiteNodeWriterProfile, func() inventory.ClusterNodesPage,
) {
	t.Helper()
	db, api := setupBillingSummary(t)
	const ref = "site/acceptance-node"
	dir := t.TempDir()
	path := filepath.Join(dir, "site.json")
	profile := cloud.KubernetesSiteProfile{Ref: ref, Site: localKubeSite, Name: "K3s node acceptance",
		CredentialRevision: 2, Config: config}
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"`+localKubeAccount+`","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", localKubeAccount}, path); err != nil {
		t.Fatal(err)
	}
	scheduleResponse(t, api, http.MethodPatch, siteWriteAccountPath, summaryAdmin, `"2"`, `{"action":"enable-write"}`, http.StatusOK)
	profile.CredentialRevision = 3
	profile.NodeReader = filepath.Join(dir, "node-reader.json")
	profile.NodeWriter = filepath.Join(dir, "node-writer.json")
	remote, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	reader := cloud.SiteNodeProfile{CloudIdentity: remote, CredentialRevision: profile.CredentialRevision,
		Token: fixture.NodeReader, ServiceAccount: fixture.NodeReaderAccount}
	writer := cloud.SiteNodeWriterProfile{SiteNodeProfile: reader, Nodes: []string{liveKubernetesNode}}
	writer.Token, writer.ServiceAccount = fixture.NodeWriter, fixture.NodeWriterAccount
	saveWorkloadProfile(t, profile.NodeReader, reader)
	saveWorkloadProfile(t, profile.NodeWriter, writer)
	rollout := allowSiteNodeScheduling
	if len(additionalNodes) != 0 {
		saveLiveNodeDrainProfiles(t, &profile, dir, reader, fixture)
		rollout = `{"rules":[{"region":"dev-local","action":"set-node-scheduling"},{"region":"dev-local","action":"drain-node"}]}`
	}
	saveWorkloadProfile(t, path, profile)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}, path); err != nil {
		t.Fatal(err)
	}
	registerSiteReviewer(t, db)
	scheduleResponse(t, api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, rollout, http.StatusOK)
	body := fmt.Sprintf(`{"kind":"kubernetes-nodes","region":%q,"target_id":%q,"interval_seconds":600,"enabled":true}`, profile.Site, profile.IdentityUID)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "", body, http.StatusCreated))
	manifest := filepath.Join(dir, "worker.json")
	profiles := map[string]string{ref: path}
	saveWorkloadProfile(t, manifest, profiles)
	nodesPath := strings.Replace(siteWorkloadURL(profile.IdentityUID), "/workloads?", "/nodes?", 1)
	expected := append([]string{liveKubernetesNode}, additionalNodes...)
	refresh := func() inventory.ClusterNodesPage {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, profiles, nil))
		defer func() { stop(); wait() }()
		waitSiteScheduleOutcome(t, db, schedule.ID, "success")
		var page inventory.ClusterNodesPage
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, nodesPath, summaryAdmin, "", "", http.StatusOK), &page)
		if page.Snapshot == "" || len(page.Nodes) != len(expected) {
			t.Fatal("live cluster snapshot has an unexpected node count")
		}
		for i, node := range page.Nodes {
			if node.Name != expected[i] || node.Ready != "True" {
				t.Fatal("live cluster snapshot has an unexpected or unready node")
			}
		}
		return page
	}
	return siteWriteFixture{db: db, api: api, manifest: manifest, writerPath: profile.NodeWriter, version: `"3"`}, writer, refresh
}

func runLiveNodeScheduling(t *testing.T, site siteWriteFixture, wire *liveKubernetesMutationTraffic,
	cluster string, page inventory.ClusterNodesPage, desired bool,
) operations.Operation {
	t.Helper()
	baseline := wire.requests.Load()
	dropped := wire.dropped.Load()
	node := page.Nodes[0]
	input := operations.NodeSchedulingInput{Account: localKubeAccount, Region: localKubeSite,
		AssetID: cluster, Snapshot: page.Snapshot, UID: node.UID, Name: node.Name, Unschedulable: &desired}
	op := submitSiteWorkloadOperation(t, site.api, siteNodeSchedulingPath, fmt.Sprintf("live-node-unschedulable-%t", desired),
		site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	if wire.requests.Load() != baseline {
		t.Fatal("node was patched before independent approval")
	}
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	if reason := waitWorkloadScale(t, site.db, op.ID, "observing"); reason != "submission_outcome_unknown" || wire.dropped.Load() != dropped+1 {
		t.Fatal("node scheduling did not lose a successful API Server response")
	}
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	expediteWorkloadScale(t, site.db, op.ID)
	waitLiveKubernetesOperation(t, site.db, op.ID, "succeeded", operations.NodeSchedulingObserved)
	assertSiteWorkloadApprovalEvents(t, site, op.ID)
	if wire.requests.Load() != baseline+1 {
		t.Fatal("node scheduling did not reconcile with exactly one PATCH")
	}
	return op
}

func readLiveNodeSchedulingEvidence(t *testing.T, site siteWriteFixture, version string, op operations.Operation, desired bool,
	workloads operations.NodeRecoveryWorkloads,
) operations.NodeSchedulingEvidenceReport {
	t.Helper()
	var output bytes.Buffer
	store := operations.NewStore(site.db)
	err := cloud.RunNodeSchedulingEvidence(t.Context(), store, identity.Scope{Tenant: "tenant", Project: "shared"},
		summaryAdmin, site.manifest, op.ID, workloads, &output)
	if err == nil || output.Len() != 0 {
		t.Fatal("node evidence was available from another project")
	}
	err = cloud.RunNodeSchedulingEvidence(t.Context(), store, identity.Scope{Tenant: "tenant", Project: "finance"},
		summaryAdmin, site.manifest, op.ID, workloads, &output)
	if err != nil {
		t.Fatal(err)
	}
	var report operations.NodeSchedulingEvidenceReport
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || !report.Passed ||
		report.Observation == nil || report.Observation.Unschedulable == nil || *report.Observation.Unschedulable != desired ||
		report.KubernetesGitVersion != version || report.InventoryVersion.Version != version ||
		!report.Lifecycle.Valid(op.ID) || !workloads.Match(report.WorkloadRecovery) {
		t.Fatalf("live node scheduling evidence was incomplete: %v", decodeErr)
	}
	return report
}

func waitLiveSchedulingPods(t *testing.T, reader liveKubernetesReader, original string, restored bool) {
	t.Helper()
	path := "/api/v1/namespaces/" + liveKubernetesNamespace + "/pods?labelSelector=" + url.QueryEscape("app="+liveKubernetesWorkload)
	pitrWait(t, fmt.Sprintf("original Pod ready and additional Pod restored=%t", restored), func(context.Context) (bool, error) {
		var list struct {
			Items []struct {
				Metadata struct {
					UID string `json:"uid"`
				} `json:"metadata"`
				Spec struct {
					Node string `json:"nodeName"`
				} `json:"spec"`
				Status struct {
					Conditions []struct {
						Type, Status, Reason string
					} `json:"conditions"`
				} `json:"status"`
			} `json:"items"`
		}
		if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &list); err != nil || len(list.Items) != 2 {
			return false, err
		}
		var originalReady, additionalReady bool
		for _, pod := range list.Items {
			for _, condition := range pod.Status.Conditions {
				switch {
				case pod.Metadata.UID == original && condition.Type == "Ready":
					originalReady = condition.Status == "True" && pod.Spec.Node == liveKubernetesNode
				case pod.Metadata.UID != original && restored && condition.Type == "Ready":
					additionalReady = condition.Status == "True" && pod.Spec.Node == liveKubernetesNode
				case pod.Metadata.UID != original && !restored && condition.Type == "PodScheduled":
					additionalReady = condition.Status == "False" && condition.Reason == "Unschedulable" && pod.Spec.Node == ""
				}
			}
		}
		return originalReady && additionalReady, nil
	})
}
