package cloudtest

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const liveUnhealthyDrainFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_UNHEALTHY_DRAIN_FIXTURE"

func TestAcceptanceLiveKubernetesSiteUnhealthyPodDrain(t *testing.T) {
	path := os.Getenv(liveUnhealthyDrainFixtureEnv)
	if path == "" {
		t.Skip("未配置独立的 Kubernetes 未就绪 Pod 驱逐夹具")
	}
	fixture := readLiveKubernetesFixture(t, path)
	checkLiveMaintenanceIdentities(t, fixture.Reader.Token, fixture.WriterToken, fixture.NodeReader, fixture.NodeWriter,
		fixture.DrainReader, fixture.DrainWriter)
	reader := newLiveKubernetesReader(t, fixture.Reader)
	original := waitLiveUnhealthyDrainPod(t, reader, liveKubernetesNode, "")
	drainConfig := fixture.Reader
	drainConfig.Token = fixture.DrainReader
	budgetReader := newLiveKubernetesReader(t, drainConfig)
	waitLiveDrainBudget(t, budgetReader, 0, 0)

	evictionPath := liveDrainPodsPath + "/" + original.Name + "/eviction"
	config, wires := liveKubernetesResponseLoss(t, fixture.Reader, reader.client.Transport, map[string]string{http.MethodPost: evictionPath})
	wire := wires[http.MethodPost]
	wire.dropNext.Store(false)
	site, _, refresh := prepareLiveNodeScheduling(t, config, fixture, liveKubernetesDrainDestination)
	current := refresh()
	if !current.Nodes[0].Unschedulable || current.Nodes[1].Unschedulable {
		t.Fatal("验收要求源节点已禁用调度且目标节点可调度")
	}
	node := provider.NodeDrainTarget{UID: current.Nodes[0].UID, Name: current.Nodes[0].Name}
	before := readLiveDrainPreview(t, site, config.IdentityUID, current.Snapshot, node)
	assertLiveDrainBlocked(t, before, original)
	// 使用原 UID 和 dryRun，独立证明真实准入会拒绝默认预算下的驱逐。
	body := fmt.Sprintf(`{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":%q,"namespace":%q},"deleteOptions":{"dryRun":["All"],"preconditions":{"uid":%q}}}`,
		original.Name, liveKubernetesNamespace, original.UID)
	writeLiveDrainPolicyFixture(t, reader, http.MethodPost, evictionPath+"?dryRun=All", fixture.DrainWriter, "application/json", body, http.StatusTooManyRequests)
	stale := submitLiveDrain(t, site, config.IdentityUID, current.Snapshot, "live-node-drain-stale-policy", before, original)

	pdbPath := "/apis/policy/v1/namespaces/" + liveKubernetesNamespace + "/poddisruptionbudgets/" + liveKubernetesWorkload
	writeLiveDrainPolicyFixture(t, reader, http.MethodPatch, pdbPath, fixture.WriterToken, "application/merge-patch+json",
		`{"spec":{"unhealthyPodEvictionPolicy":"AlwaysAllow"}}`, http.StatusOK)
	waitLiveDrainBudget(t, budgetReader, 0, 0)
	after := readLiveDrainPreview(t, site, config.IdentityUID, current.Snapshot, node)
	if before.Fingerprint == after.Fingerprint || after.OutsideScope != 0 || len(after.Pods) != 1 || after.Pods[0].UID != original.UID ||
		after.Pods[0].Disposition != provider.DrainEligible || after.Pods[0].Reason != "unhealthy_eviction_always_allow" {
		t.Fatalf("策略变更后未更新原 Pod 的审批判定：%+v", after.Pods)
	}
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	waitLiveKubernetesOperation(t, site.db, stale.ID, "failed", "node_drain_plan_changed")
	waitNodeDrainStep(t, site.db, stale.ID, 1, "pending", 0)
	if wire.requests.Load() != 0 {
		t.Fatal("旧审批发出了驱逐请求")
	}

	approved := submitLiveDrain(t, site, config.IdentityUID, current.Snapshot, "live-node-drain-always-allow", after, original)
	waitLiveKubernetesOperation(t, site.db, approved.ID, "succeeded", operations.NodeDrainObserved)
	waitLiveUnhealthyDrainPod(t, reader, liveKubernetesDrainDestination, original.UID)
	waitLiveDrainBudget(t, budgetReader, 0, 0)
	readLiveDrainEvidence(t, site, fixture.GitVersion, approved.ID, after, 1)
	if wire.requests.Load() != 1 || wire.throttled.Load() != 0 || wire.dropped.Load() != 0 {
		t.Fatal("新审批没有通过真实 API Server 的一次驱逐结案")
	}
}

func waitLiveUnhealthyDrainPod(t *testing.T, reader liveKubernetesReader, node, previousUID string) liveDrainPod {
	t.Helper()
	var pod liveDrainPod
	pitrWait(t, "验收节点上唯一未就绪的 Running Pod", func(context.Context) (bool, error) {
		pods := readLiveDrainPods(t, reader)
		if len(pods) != 1 || pods[0].UID == "" || pods[0].UID == previousUID || pods[0].Node != node || pods[0].Phase != "Running" || pods[0].Ready {
			return false, nil
		}
		pod = pods[0]
		return true, nil
	})
	return pod
}

func writeLiveDrainPolicyFixture(t *testing.T, reader liveKubernetesReader, method, path, token, contentType, body string, status int) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, reader.endpoint+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", contentType)
	response, err := reader.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != status {
		t.Fatalf("验收 %s 请求期望 HTTP %d，实际 HTTP %d", method, status, response.StatusCode)
	}
}
