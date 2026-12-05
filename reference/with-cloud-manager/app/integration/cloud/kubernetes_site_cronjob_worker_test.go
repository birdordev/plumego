package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

const cronJobWorkerToken = "fixture-cronjob-operation-writer"
const siteCronJobOperationRoute = projectBudgetRoot + "/kubernetes-cronjobs/suspension"

func TestAcceptanceKubernetesSiteCronJobOperation(t *testing.T) {
	resource := &cronJobWorkerFixture{generation: 7}
	collector := &workloadFixture{alternateBearer: cronJobWorkerToken,
		mutation: func(w http.ResponseWriter, r *http.Request) bool { return resource.serve(t, w, r) }}
	site := prepareSiteWorkloadWriter(t, collector, "cronjob")
	input := operations.CronJobSuspensionInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
		Snapshot: site.snapshot, UID: "cron-uid", Namespace: "allowed", Name: "billing-report", Suspended: new(true)}
	submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-not-enabled", site.version, input, http.StatusForbidden)
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`,
		`{"rules":[{"region":"dev-local","action":"set-cronjob-suspension"}]}`, http.StatusOK)
	missing := input
	missing.Suspended = nil
	submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-no-state", site.version, missing, http.StatusBadRequest)
	canceled := submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-cancel", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, canceled.ID, siteReviewerToken, http.StatusOK)
	workloadScaleHTTP(t, site.api, http.MethodPost, projectBudgetRoot+"/operations/"+canceled.ID+"/cancellation", summaryAdmin, "", "", struct{}{}, http.StatusOK)
	resource.assertState(t, 0, false, 7, "")
	op := submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-pause", site.version, input, http.StatusAccepted)
	if again := submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-pause", site.version, input, http.StatusAccepted); again.ID != op.ID {
		t.Fatal("identical CronJob requests were not deduplicated")
	}
	api := httptest.NewTLSServer(site.api)
	t.Cleanup(api.Close)
	var request, output bytes.Buffer
	if err := json.NewEncoder(&request).Encode(input); err != nil {
		t.Fatal(err)
	}
	args := []string{"set-cronjob-suspension", "tenant", "finance", "--idempotency-key", "cronjob-pause", "--if-match", strings.Trim(site.version, `"`)}
	if err := commands.RunOperationsClient(t.Context(), args, api.URL, summaryAdmin, &request, &output, api.Client().Transport); err != nil ||
		!bytes.Contains(output.Bytes(), []byte(op.ID)) {
		t.Fatalf("CLI did not resolve the existing CronJob operation: %v", err)
	}
	changed := input
	changed.Suspended = new(false)
	submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-pause", site.version, changed, http.StatusConflict)
	var detail operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, site.api, http.MethodGet, projectBudgetRoot+"/operations/"+op.ID,
		summaryAdmin, "", "", nil, http.StatusOK), &detail)
	intent := detail.CronJobSuspensionIntent
	if intent == nil || intent.Generation != 7 || !intent.Suspended || intent.KubernetesVersion != siteWorkloadGitVersion || intent.Snapshot != site.snapshot {
		t.Fatalf("wrong approved intent: %+v", intent)
	}
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	if _, err := site.db.ExecContext(t.Context(), `UPDATE cmp_operation_tasks SET topic='cmp.instance.v1' WHERE id=$1`, op.ID); err == nil {
		t.Fatal("the dedicated task could be changed to a topic claimed by old workers")
	}
	writerProfile, err := os.ReadFile(site.writerPath)
	if err != nil {
		t.Fatal(err)
	}
	execBillingSummary(t, site.db, `INSERT INTO cmp_operation_read_budgets
		(provider,tenant_id,account_id,region,api_class,action,min_interval_ms,next_at)
		VALUES ('kubernetes-site','tenant','dev-kube','dev-local','observation','set-cronjob-suspension',1,clock_timestamp()+interval '5 minutes')`)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	waitWorkloadScale(t, site.db, op.ID, "observing")
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	execBillingSummary(t, site.db, `UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE action='set-cronjob-suspension'`)
	expediteWorkloadScale(t, site.db, op.ID)
	if reason := waitWorkloadScale(t, site.db, op.ID, "succeeded"); reason != "cronjob_suspension_observed" {
		t.Fatalf("lost CronJob response was not reconciled through the reader: %q", reason)
	}
	assertSiteWorkloadApprovalEvents(t, site, op.ID)
	resource.assertState(t, 1, true, 8, op.ID)
	if err := os.WriteFile(site.writerPath, writerProfile, 0o600); err != nil {
		t.Fatal(err)
	}
	input.Snapshot = refreshCronJobOperationSnapshot(t, site, "anchor-uid").Snapshot
	input.Suspended = new(false)
	resume := submitSiteWorkloadOperation(t, site.api, siteCronJobOperationRoute, "cronjob-resume", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, resume.ID, siteReviewerToken, http.StatusOK)
	waitWorkloadScale(t, site.db, resume.ID, "observing")
	expediteWorkloadScale(t, site.db, resume.ID)
	if reason := waitWorkloadScale(t, site.db, resume.ID, "succeeded"); reason != "cronjob_suspension_observed" {
		t.Fatalf("the approved resume was not reconciled: %q", reason)
	}
	resource.assertState(t, 2, false, 9, resume.ID)
}

func refreshCronJobOperationSnapshot(t *testing.T, site siteWriteFixture, cluster string) inventory.ClusterWorkloadsPage {
	t.Helper()
	var profiles map[string]string
	if err := cloud.LoadPrivateProfile(site.manifest, &profiles); err != nil {
		t.Fatal(err)
	}
	var schedule string
	if err := site.db.QueryRowContext(t.Context(), `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL
		WHERE (tenant_id,account_id,kind)=('tenant','dev-kube','kubernetes-workloads') RETURNING schedule_id::text`).Scan(&schedule); err != nil {
		t.Fatal(err)
	}
	stopInventory, waitInventory := runManagedSchedule(t, site.db, cloud.InventoryScheduleExecutor(site.db, profiles, nil))
	waitSiteScheduleOutcome(t, site.db, schedule, "success")
	stopInventory()
	waitInventory()
	return readSiteWorkloads(t, site.api, siteWorkloadURL(cluster), http.StatusOK)
}

type cronJobWorkerFixture struct {
	mu                 sync.Mutex
	generation, writes int
	suspended          bool
	operation          string
}

func (f *cronJobWorkerFixture) assertState(t *testing.T, writes int, suspended bool, generation int, operation string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes != writes || f.suspended != suspended || f.generation != generation || f.operation != operation {
		t.Fatalf("unexpected remote execution: writes=%d, suspended=%t, generation=%d, operation=%q",
			f.writes, f.suspended, f.generation, f.operation)
	}
}

func (f *cronJobWorkerFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	const collection = "/apis/batch/v1/namespaces/allowed/cronjobs"
	if r.URL.Path != collection && r.URL.Path != collection+"/billing-report" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	auth := r.Header.Get("Authorization")
	if r.Method == http.MethodPatch && r.URL.Path == collection+"/billing-report" && auth == "Bearer "+cronJobWorkerToken {
		var patch struct {
			Metadata struct {
				UID         string            `json:"uid"`
				Version     string            `json:"resourceVersion"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
			Spec struct{ Suspend bool } `json:"spec"`
		}
		if json.NewDecoder(r.Body).Decode(&patch) != nil || patch.Metadata.UID != "cron-uid" ||
			patch.Metadata.Version != strconv.Itoa(f.generation) || patch.Spec.Suspend == f.suspended {
			t.Error("invalid CronJob patch")
			w.WriteHeader(http.StatusConflict)
			return true
		}
		f.operation = patch.Metadata.Annotations["cloud-manager.plumego.io/cronjob-suspension-operation"]
		f.writes++
		f.generation++
		f.suspended = patch.Spec.Suspend
		if f.suspended {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
	} else if r.Method != http.MethodGet || auth != "Bearer "+workloadBearer {
		t.Error("CronJob used the wrong credentials")
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	item := map[string]any{"apiVersion": "batch/v1", "kind": "CronJob",
		"metadata": map[string]any{"uid": "cron-uid", "namespace": "allowed", "name": "billing-report",
			"generation": f.generation, "resourceVersion": strconv.Itoa(f.generation),
			"annotations": map[string]string{"cloud-manager.plumego.io/cronjob-suspension-operation": f.operation}},
		"spec": map[string]any{"suspend": f.suspended, "schedule": "0 0 * * *"}}
	if r.URL.Path == collection {
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "batch/v1", "kind": "CronJobList",
			"metadata": map[string]string{"resourceVersion": strconv.Itoa(f.generation)}, "items": []any{item}})
		return true
	}
	writeWorkloadFixture(t, w, item)
	return true
}
