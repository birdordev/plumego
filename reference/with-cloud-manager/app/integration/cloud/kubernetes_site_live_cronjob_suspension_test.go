package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"with-cloud-manager/app/services/cloud"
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
	site := prepareSiteWorkloadConnection(t, profile, profilePath, "cronjob", fixture.WriterToken, writerAccount)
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
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	if reason := waitWorkloadScale(t, site.db, pause.ID, "observing"); reason != "submission_outcome_unknown" || wire.dropped.Load() != 1 || wire.requests.Load() != 1 {
		t.Fatalf("未能在真实写入成功后丢弃唯一的第一个回执: %s", reason)
	}
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	execBillingSummary(t, site.db, `UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE action='set-cronjob-suspension'`)
	expediteWorkloadScale(t, site.db, pause.ID)
	waitLiveKubernetesOperation(t, site.db, pause.ID, "succeeded", "cronjob_suspension_observed")
	assertSiteWorkloadApprovalEvents(t, site, pause.ID)
	original.assertChange(t, readLiveCronJobSuspension(t, reader, target), pause.ID, true, 1)
	if wire.requests.Load() != 1 {
		t.Fatal("只读对账期间再次派发了暂停请求")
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
	input.Snapshot, input.Suspended = updated.Snapshot, new(false)
	resume := submit("live-cronjob-resume", http.StatusAccepted)
	approveSiteWorkload(t, site.api, resume.ID, siteReviewerToken, http.StatusOK)
	waitWorkloadScale(t, site.db, resume.ID, "observing")
	expediteWorkloadScale(t, site.db, resume.ID)
	waitLiveKubernetesOperation(t, site.db, resume.ID, "succeeded", "cronjob_suspension_observed")
	assertSiteWorkloadApprovalEvents(t, site, resume.ID)
	original.assertChange(t, readLiveCronJobSuspension(t, reader, target), resume.ID, false, 2)
	if wire.requests.Load() != 2 || wire.dropped.Load() != 1 {
		t.Fatal("暂停和恢复各自应只有一次真实写入")
	}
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
