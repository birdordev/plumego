package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const liveCronJobSuspensionFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_CRONJOB_SUSPENSION_FIXTURE"
const liveCronJobSuspensionName = "acceptance-suspension"

func TestAcceptanceLiveKubernetesSiteCronJobSuspension(t *testing.T) {
	path := os.Getenv(liveCronJobSuspensionFixtureEnv)
	if path == "" {
		t.Skip("未配置隔离的 K3s CronJob 调度验收夹具")
	}
	fixture := readLiveKubernetesFixture(t, path)
	readerAccount, writerAccount := fixture.Reader.ServiceAccount, fixture.WriterServiceAccount
	if readerAccount == nil || writerAccount == nil || readerAccount.Name != "cronjob-reader" ||
		writerAccount.Name != "cronjob-suspender" || readerAccount.Namespace != liveKubernetesNamespace ||
		writerAccount.Namespace != liveKubernetesNamespace || readerAccount.UID == writerAccount.UID {
		t.Fatal("验收要求独立且绑定 UID 的 CronJob 读写 ServiceAccount")
	}
	reader := newLiveKubernetesReader(t, fixture.Reader)
	target := "/apis/batch/v1/namespaces/" + liveKubernetesNamespace + "/cronjobs/" + liveCronJobSuspensionName
	original := readLiveCronJobSuspension(t, reader, target)
	if original.Spec.Suspend || original.Metadata.Generation < 1 || original.Spec.Schedule != "0 0 31 12 *" ||
		original.Spec.StartingDeadlineSeconds != 20 || original.Metadata.Operation != "" {
		t.Fatal("验收要求使用新建的专用 CronJob")
	}
	proxy, wires := liveKubernetesResponseLoss(t, fixture.Reader, reader.client.Transport, map[string]string{http.MethodPatch: target})
	wire := wires[http.MethodPatch]
	profile := cloud.KubernetesSiteProfile{Ref: "site/live-k3s-cronjob", CredentialRevision: 2, Site: localKubeSite,
		Name: "Kubernetes acceptance", Config: proxy}
	profilePath := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, profilePath, profile)
	releaseFrom := time.Now().UTC().Truncate(time.Microsecond)
	site := prepareSiteWorkloadConnection(t, profile, profilePath, "cronjob", fixture.WriterToken, writerAccount)
	release := startLiveCronJobRelease(t, &site)
	cluster := fixture.Reader.IdentityUID
	workloads := readSiteWorkloads(t, site.api, siteWorkloadURL(cluster), http.StatusOK)
	position := slices.IndexFunc(workloads.Workloads, func(item provider.ClusterWorkload) bool {
		return item.Kind == "CronJob" && item.UID == original.Metadata.UID
	})
	if position < 0 || workloads.Workloads[position].Generation != original.Metadata.Generation {
		t.Fatal("云管盘点未保存真实 CronJob 的代次")
	}
	input := operations.CronJobSuspensionInput{Account: localKubeAccount, Region: localKubeSite, AssetID: cluster,
		Snapshot: workloads.Snapshot, UID: original.Metadata.UID, Namespace: liveKubernetesNamespace,
		Name: liveCronJobSuspensionName, Suspended: new(true)}
	submit := func(key string, status int) operations.Operation {
		t.Helper()
		return submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, key, site.version, input, status)
	}
	submit("live-cronjob-not-enabled", http.StatusForbidden)
	allowLiveKubernetesWrite(t, site, "set-cronjob-suspension")
	pause := submit("live-cronjob-pause", http.StatusAccepted)
	approveSiteWorkload(t, site.api, pause.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, pause.ID, siteReviewerToken, http.StatusOK)

	execBillingSummary(t, site.db, `INSERT INTO cmp_operation_read_budgets
		(provider,tenant_id,account_id,region,api_class,action,min_interval_ms,next_at)
		VALUES ('kubernetes-site','tenant','dev-kube','dev-local','observation','set-cronjob-suspension',1,clock_timestamp()+interval '5 minutes')`)
	writerProfile, err := os.ReadFile(site.writerPath)
	if err != nil {
		t.Fatal(err)
	}
	stop := release.startWorker(t, site)
	defer stop()
	if reason := waitWorkloadScale(t, site.db, pause.ID, "observing"); reason != "submission_outcome_unknown" || wire.dropped.Load() != 1 || wire.requests.Load() != 1 {
		t.Fatalf("未能在真实写入成功后丢弃唯一的第一个回执: %s", reason)
	}
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	execBillingSummary(t, site.db, `UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE action='set-cronjob-suspension'`)
	expediteWorkloadScale(t, site.db, pause.ID)
	waitLiveKubernetesOperation(t, site.db, pause.ID, "succeeded", operations.CronJobSuspensionObserved)
	assertSiteWorkloadApprovalEvents(t, site, pause.ID)
	original.assertChange(t, readLiveCronJobSuspension(t, reader, target), pause.ID, true, 1)
	if wire.requests.Load() != 1 {
		t.Fatal("只读对账期间再次派发了暂停请求")
	}

	pauseEvidence := release.captureEvidence(t, site, pause.ID, original.Metadata.UID, true)
	var forbidden bytes.Buffer
	store := operations.NewStore(site.db)
	for _, denied := range []identity.Scope{{Tenant: "tenant", Project: "shared"}, {Tenant: "outside", Project: "finance"}} {
		if err := cloud.RunCronJobSuspensionEvidence(t.Context(), store, denied, summaryAdmin, site.manifest, pause.ID, &forbidden); err == nil || forbidden.Len() != 0 {
			t.Fatal("其他项目或租户不应收到调度证据")
		}
	}

	if err := os.WriteFile(site.writerPath, writerProfile, 0o600); err != nil {
		t.Fatal(err)
	}
	updated := refreshCronJobOperationSnapshot(t, site, cluster)
	if updated.Snapshot == input.Snapshot || !slices.ContainsFunc(updated.Workloads, func(item provider.ClusterWorkload) bool {
		return item.UID == original.Metadata.UID && item.Generation == original.Metadata.Generation+1 && item.Suspended != nil && *item.Suspended
	}) {
		t.Fatal("暂停后未发布新的真实快照")
	}
	input.Suspended = new(false)
	submit("live-cronjob-stale-snapshot", http.StatusPreconditionFailed)
	input.Snapshot = updated.Snapshot
	resume := submit("live-cronjob-resume", http.StatusAccepted)
	approveSiteWorkload(t, site.api, resume.ID, siteReviewerToken, http.StatusOK)
	waitWorkloadScale(t, site.db, resume.ID, "observing")
	expediteWorkloadScale(t, site.db, resume.ID)
	waitLiveKubernetesOperation(t, site.db, resume.ID, "succeeded", operations.CronJobSuspensionObserved)
	assertSiteWorkloadApprovalEvents(t, site, resume.ID)
	restored := readLiveCronJobSuspension(t, reader, target)
	original.assertChange(t, restored, resume.ID, false, 2)
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	resumeEvidence := release.captureEvidence(t, site, resume.ID, original.Metadata.UID, false)
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	if err := cloud.RunCronJobSuspensionEvidence(t.Context(), store, project, summaryAdmin, site.manifest, pause.ID, &forbidden); err == nil || forbidden.Len() != 0 {
		t.Fatal("被后续调度操作覆盖的账本记录不应重新生成证据")
	}
	if wire.requests.Load() != 2 || wire.dropped.Load() != 1 {
		t.Fatal("暂停和恢复各自应只有一次真实写入")
	}
	if release.binary != "" {
		release.verify(t, releaseFrom, cluster, fixture.GitVersion, pauseEvidence, resumeEvidence, restored,
			wire.requests.Load(), wire.dropped.Load())
	}
}

func (r liveCronJobRelease) captureEvidence(t *testing.T, site siteWriteFixture, operation, uid string, suspended bool) liveCronJobEvidence {
	t.Helper()
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	if !cloudmanager.ValidCommand([]string{"verify-cronjob-suspension", project.Tenant, project.Project, operation}) {
		t.Fatal("CLI 未注册 CronJob 调度采证")
	}
	var raw []byte
	if r.binary != "" {
		var err error
		raw, err = r.command(t, "CLOUD_MANAGER_WORKER_PROFILES="+site.manifest, nil,
			"verify-cronjob-suspension", project.Tenant, project.Project, operation)
		if err != nil {
			t.Fatalf("候选进程只读采证失败: %v", err)
		}
	} else {
		var output bytes.Buffer
		if err := cloud.RunCronJobSuspensionEvidence(t.Context(), operations.NewStore(site.db), project, summaryAdmin, site.manifest, operation, &output); err != nil {
			t.Fatalf("只读采证失败: %v", err)
		}
		raw = output.Bytes()
	}
	var report operations.CronJobSuspensionEvidenceReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if !report.Passed || report.Operation != operation || report.Project != project.Project ||
		report.Intent.UID != uid || report.Intent.Suspended != suspended || report.Observation == nil ||
		!report.Observation.Matches(report.Intent.CronJobSuspensionChange, operation) || !report.Lifecycle.Valid(operation) ||
		report.KubernetesGitVersion != report.Intent.KubernetesVersion || report.InventoryVersion.Version != report.KubernetesGitVersion {
		t.Fatal("采证未关联真实状态、审批和集群版本")
	}
	if r.binary != "" && (report.BuildRevision != r.revision || report.Lifecycle.Dispatch.DispatchWorkerRevision != r.revision) {
		t.Fatal("采证和账本中的 Worker 构建版本须与候选一致")
	}
	return liveCronJobEvidence{report: report, raw: raw}
}

type liveCronJobSuspensionState struct {
	Metadata struct {
		UID         string            `json:"uid"`
		Generation  int64             `json:"generation"`
		Annotations map[string]string `json:"annotations"`
		Operation   string            `json:"-"`
	} `json:"metadata"`
	Spec struct {
		Suspend                 bool            `json:"suspend"`
		Schedule                string          `json:"schedule"`
		TimeZone                string          `json:"timeZone"`
		StartingDeadlineSeconds int64           `json:"startingDeadlineSeconds"`
		JobTemplate             json.RawMessage `json:"jobTemplate"`
	} `json:"spec"`
}

func readLiveCronJobSuspension(t *testing.T, reader liveKubernetesReader, path string) liveCronJobSuspensionState {
	t.Helper()
	var state liveCronJobSuspensionState
	if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &state); err != nil {
		t.Fatal(err)
	}
	state.Metadata.Operation = state.Metadata.Annotations["cloud-manager.plumego.io/cronjob-suspension-operation"]
	return state
}

func (original liveCronJobSuspensionState) assertChange(t *testing.T, current liveCronJobSuspensionState, operation string, suspended bool, delta int64) {
	t.Helper()
	if current.Metadata.UID != original.Metadata.UID || current.Metadata.Generation != original.Metadata.Generation+delta ||
		current.Metadata.Operation != operation || current.Spec.Suspend != suspended ||
		current.Spec.Schedule != original.Spec.Schedule || current.Spec.TimeZone != original.Spec.TimeZone ||
		current.Spec.StartingDeadlineSeconds != original.Spec.StartingDeadlineSeconds ||
		!bytes.Equal(current.Spec.JobTemplate, original.Spec.JobTemplate) {
		t.Fatal("真实 CronJob 的调度状态、操作标记或未授权字段与预期不符")
	}
}
