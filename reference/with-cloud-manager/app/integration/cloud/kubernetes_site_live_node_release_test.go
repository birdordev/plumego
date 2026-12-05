package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const liveNodeMaintenanceReleaseBinaryEnv = "CLOUD_MANAGER_TEST_NODE_MAINTENANCE_RELEASE_BINARY"

type liveNodeMaintenanceCapture struct {
	name, action, observationKey, operation, cluster, account, region, version string
	target                                                                     map[string]any
	raw                                                                        []byte
}

type liveNodeMaintenanceRun struct {
	NodePatches        int32                                   `json:"node_patches"`
	EvictionPosts      int32                                   `json:"eviction_posts"`
	ThrottledEvictions int32                                   `json:"throttled_evictions"`
	DroppedEvictions   int32                                   `json:"dropped_eviction_receipts"`
	Recovery           operations.NodeSchedulingEvidenceReport `json:"recovery"`
}

func (r liveKubernetesReleaseProcess) captureNodeScheduling(t *testing.T, site siteWriteFixture, name string,
	observed operations.NodeSchedulingEvidenceReport, workloads operations.NodeRecoveryWorkloads,
) liveNodeMaintenanceCapture {
	t.Helper()
	if r.binary == "" {
		return liveNodeMaintenanceCapture{}
	}
	args := []string{"verify-node-scheduling", "tenant", "finance", observed.Operation}
	var input []byte
	if len(workloads) > 0 {
		args = append(args, "--workloads-stdin")
		input = marshalReclaimReleaseJSON(t, map[string]any{"workloads": workloads})
	}
	raw, err := r.command(t, cloud.ControllerProfilesEnv+"="+site.manifest, input, args...)
	if err != nil {
		t.Fatalf("候选命令采集节点调度证据失败: %v", err)
	}
	var report operations.NodeSchedulingEvidenceReport
	if err := json.Unmarshal(raw, &report); err != nil || !report.Passed || report.Operation != observed.Operation ||
		report.BuildRevision != r.revision || report.Lifecycle.Dispatch.DispatchWorkerRevision != r.revision ||
		report.KubernetesGitVersion != observed.KubernetesGitVersion || report.Cluster != observed.Cluster ||
		report.Intent.NodeSchedulingChange != observed.Intent.NodeSchedulingChange || !workloads.Match(report.WorkloadRecovery) {
		t.Fatalf("候选采证未绑定节点调度、恢复副本和 Worker 版本: %v", err)
	}
	target := map[string]any{"cluster_id": report.Cluster, "uid": report.Intent.UID, "name": report.Intent.Name,
		"unschedulable": report.Intent.Unschedulable}
	if len(workloads) > 0 {
		target["recovery_workloads"] = workloads
	}
	return liveNodeMaintenanceCapture{name: name, action: "set-node-scheduling", observationKey: "node_scheduling", operation: report.Operation,
		cluster: report.Cluster, account: report.Account, region: report.Region, version: report.KubernetesGitVersion, target: target, raw: raw}
}

func (r liveKubernetesReleaseProcess) captureNodeDrain(t *testing.T, site siteWriteFixture,
	observed operations.NodeDrainEvidenceReport,
) liveNodeMaintenanceCapture {
	t.Helper()
	if r.binary == "" {
		return liveNodeMaintenanceCapture{}
	}
	raw, err := r.command(t, cloud.ControllerProfilesEnv+"="+site.manifest, nil, "verify-node-drain", "tenant", "finance", observed.Operation)
	if err != nil {
		t.Fatalf("候选命令采集驱逐证据失败: %v", err)
	}
	var report operations.NodeDrainEvidenceReport
	if err := json.Unmarshal(raw, &report); err != nil || !report.Passed || report.Operation != observed.Operation ||
		report.BuildRevision != r.revision || report.Lifecycle.Dispatch.DispatchWorkerRevision != r.revision ||
		report.KubernetesGitVersion != observed.KubernetesGitVersion || report.Cluster != observed.Cluster ||
		report.Plan.Fingerprint != observed.Plan.Fingerprint || !slices.Equal(report.Steps, observed.Steps) {
		t.Fatalf("候选采证未绑定驱逐计划、原 Pod 步骤和 Worker 版本: %v", err)
	}
	target := map[string]any{"cluster_id": report.Cluster, "uid": report.Plan.UID, "name": report.Plan.Name, "plan_fingerprint": report.Plan.Fingerprint}
	return liveNodeMaintenanceCapture{name: "drain", action: "drain-node", observationKey: "node_drain", operation: report.Operation,
		cluster: report.Cluster, account: report.Account, region: report.Region, version: report.KubernetesGitVersion, target: target, raw: raw}
}

func (r liveKubernetesReleaseProcess) verifyNodeMaintenance(t *testing.T, from time.Time, captures []liveNodeMaintenanceCapture,
	run liveNodeMaintenanceRun,
) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	archive := reclaimReleaseArchive{dir: t.TempDir()}
	cases, selection := r.nodeMaintenanceRecords(t, archive, captures, run)
	policy := map[string]any{
		"version": 1, "tenant": "tenant", "project": "finance", "environment": "isolated-k3s",
		"api_base": r.baseURL, "revision": r.revision, "reviewer_public_key": hex.EncodeToString(public),
		"from": from, "until": time.Now().UTC().Truncate(time.Microsecond),
		"require_api_revision": true, "require_worker_revision": true, "cases": cases,
		"node_maintenance": []map[string]string{{"name": "acceptance-node", "cordon_case": "cordon", "drain_case": "drain", "uncordon_case": "uncordon"}},
	}
	policyRef := archive.write(t, "policy.json", marshalReclaimReleaseJSON(t, policy))
	flags := []string{"tenant", "finance", "--policy", filepath.Join(archive.dir, policyRef["path"]), "--artifacts", archive.dir}
	input := marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "cases": selection})
	prepared, err := r.command(t, "", input, append([]string{"operations", "prepare-release-evidence"}, flags...)...)
	if err != nil {
		t.Fatalf("真实节点维护账本的待签归档准备失败: %v", err)
	}
	signature := archive.write(t, "signature", ed25519.Sign(private, prepared))
	verify := append([]string{"operations", "verify-release"}, flags...)
	verify = append(verify, "--signature", filepath.Join(archive.dir, signature["path"]))
	report, err := r.command(t, "", prepared, verify...)
	if err != nil {
		t.Fatalf("真实 K3s 节点维护联合验签失败: %v", err)
	}
	assertLiveNodeMaintenanceRelease(t, report, captures, true)

	archive.write(t, "drain-observation.json", append(bytes.Clone(captures[1].raw), '\n'))
	report, err = r.command(t, "", prepared, verify...)
	if err == nil {
		t.Fatal("已签驱逐原件被改写后仍通过验签")
	}
	assertLiveNodeMaintenanceRelease(t, report, captures, false)
}

func (r liveKubernetesReleaseProcess) nodeMaintenanceRecords(t *testing.T, archive reclaimReleaseArchive,
	captures []liveNodeMaintenanceCapture, run liveNodeMaintenanceRun,
) (cases, selection []map[string]any) {
	t.Helper()
	for _, capture := range captures {
		cases = append(cases, map[string]any{"name": capture.name, "provider": provider.KubernetesSite, "account": capture.account,
			"region": capture.region, "action": capture.action, "expected_status": "succeeded", "resource_kind": provider.KubernetesCluster,
			"provider_api_version": capture.version, capture.observationKey: capture.target})
		status, events, err := r.api.request(t.Context(), http.MethodGet, projectBudgetRoot+"/operations/"+capture.operation+"/events", "", nil)
		if err != nil || status != http.StatusOK {
			t.Fatalf("候选 API 查询节点维护操作事件失败: status=%d error=%v", status, err)
		}
		load := map[string]any{"operation_id": capture.operation, "target": capture.target, "node_patches": run.NodePatches,
			"eviction_posts": run.EvictionPosts, "throttled_evictions": run.ThrottledEvictions, "dropped_eviction_receipts": run.DroppedEvictions}
		rollback := map[string]any{"source_operation_id": capture.operation, "restored_by": run.Recovery.Operation,
			"workload_recovery": run.Recovery.WorkloadRecovery}
		selection = append(selection, map[string]any{
			"name": capture.name, "operation_id": capture.operation, "asset_id": capture.cluster, "provider_api_version": capture.version,
			"load_profile":         archive.write(t, capture.name+"-load.json", marshalReclaimReleaseJSON(t, load)),
			"raw_result":           archive.write(t, capture.name+"-events.json", events),
			"rollback":             archive.write(t, capture.name+"-rollback.json", marshalReclaimReleaseJSON(t, rollback)),
			capture.observationKey: archive.write(t, capture.name+"-observation.json", capture.raw),
			"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0,
				"duplicate_effects": 0, "stale_writer_success": 0},
		})
	}
	return cases, selection
}

func assertLiveNodeMaintenanceRelease(t *testing.T, raw []byte, captures []liveNodeMaintenanceCapture, wantPass bool) {
	t.Helper()
	var result struct {
		Passed   bool `json:"passed"`
		Revision bool `json:"api_revision_verified"`
		Cases    []struct {
			Operation string   `json:"operation_id"`
			Issues    []string `json:"issues"`
			Passed    bool     `json:"passed"`
		} `json:"cases"`
		Maintenance []struct {
			Passed bool   `json:"passed"`
			Cases  int    `json:"cases_verified"`
			Failed string `json:"failed_case"`
			Issue  string `json:"issue"`
		} `json:"node_maintenance"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Passed != wantPass || !result.Revision ||
		len(result.Maintenance) != 1 || len(result.Cases) != len(captures) {
		t.Fatalf("候选节点维护验签报告不完整: %+v，%v", result, err)
	}
	for i, capture := range captures {
		if result.Cases[i].Operation != capture.operation || result.Cases[i].Passed != (wantPass || i != 1) {
			t.Fatalf("验签结果未关联真实节点维护操作: %+v", result.Cases[i])
		}
	}
	group := result.Maintenance[0]
	if wantPass {
		if !group.Passed || group.Cases != 3 || group.Issue != "" {
			t.Fatalf("节点维护三步未全部通过: %+v", group)
		}
	} else if group.Passed || group.Cases != 1 || group.Failed != "drain" || group.Issue != "node_maintenance_case_unverified" ||
		!slices.Contains(result.Cases[1].Issues, "node_drain_artifact_unverified") {
		t.Fatalf("改写驱逐报告后应定位到该步骤: %+v，%v", group, result.Cases[1].Issues)
	}
}
