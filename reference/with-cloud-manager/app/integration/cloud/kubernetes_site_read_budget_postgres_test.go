package cloudtest

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceKubernetesSiteReadBudgets(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/site-read-budgets"
	const remote = "kubernetes-site:anchor-uid:dev-local"
	var requests atomic.Int32
	var delayNodePage atomic.Bool
	nodes := &siteNodeFixture{}
	workloads := &workloadFixture{watch: func(w http.ResponseWriter, _ *http.Request, _ string) {
		writeWorkloadFixture(t, w, map[string]any{"type": "BOOKMARK", "object": map[string]any{"metadata": map[string]string{"resourceVersion": "4"}}})
	}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+nodeBearer || r.URL.Path == "/version" {
			if r.URL.Path == "/api/v1/nodes" && r.URL.Query().Get("continue") == "" && delayNodePage.CompareAndSwap(true, false) {
				if _, err := db.ExecContext(r.Context(), `UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '1 hour'
					WHERE (provider,remote_identity,api_class)=($1,$2,'control-read')`, provider.KubernetesSite, remote); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			nodes.serve(t, w, r)
			return
		}
		workloads.serve(t, w, r)
	}))
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	profile.NodeReader = filepath.Join(filepath.Dir(path), "node-reader.json")
	saveWorkloadProfile(t, profile.NodeReader, cloud.SiteNodeProfile{CloudIdentity: remote, CredentialRevision: 2, Token: nodeBearer})
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_read_budgets (provider,remote_identity,api_class,min_interval_ms)
		VALUES ($1,$2,'identity',1),($1,$2,'control-read',1)`, provider.KubernetesSite, remote)
	execute := cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil)
	for _, kind := range []string{string(provider.KubernetesCluster), controller.NodeScheduleKind, controller.WorkloadScheduleKind, controller.WorkloadWatchScheduleKind} {
		t.Run(kind, func(t *testing.T) {
			task := leaseSiteReadBudgetPlan(t, db, api, kind, ref)
			assertSiteScheduleReadBudgets(t, db, execute, task, remote, &requests)
			if kind != controller.NodeScheduleKind {
				return
			}
			baseline := readSiteNodes(t, api, localKubeNodes, http.StatusOK)
			execBillingSummary(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
			before := requests.Load()
			delayNodePage.Store(true)
			publish, err := execute(t.Context(), task)
			assertSiteReadDeferred(t, err)
			if publish != nil || requests.Load()-before != 2 || readSiteNodes(t, api, localKubeNodes, http.StatusOK).Snapshot != baseline.Snapshot {
				t.Fatal("rate-limited second node page published a partial snapshot or issued another request")
			}
			execBillingSummary(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
			runSiteBudgetPlan(t, db, execute, task)
			if recovered := readSiteNodes(t, api, localKubeNodes, http.StatusOK); recovered.Total != 2 || recovered.Snapshot == baseline.Snapshot {
				t.Fatalf("complete node snapshot did not recover: %+v", recovered)
			}
		})
	}
}

func leaseSiteReadBudgetPlan(t *testing.T, db *sql.DB, api http.Handler, kind, ref string) controller.Task {
	t.Helper()
	task := controller.Task{Provider: provider.KubernetesSite, CredentialRef: ref, CredentialRevision: 2, ScheduleKind: kind,
		Key: inventory.Key{Tenant: "tenant", Account: localKubeAccount, Region: localKubeSite, Kind: provider.KubernetesCluster}}
	if kind != string(provider.KubernetesCluster) {
		task.TargetID = "anchor-uid"
	}
	plan := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules", summaryAdmin, "",
		`{"kind":"`+kind+`","region":"dev-local","target_id":"`+task.TargetID+`","interval_seconds":600,"enabled":true}`, http.StatusCreated))
	err := db.QueryRowContext(t.Context(), `UPDATE cmp_inventory_schedules SET fence=fence+2,lease_until=clock_timestamp()+interval '3 minutes'
		WHERE schedule_id=$1::bigint RETURNING schedule_id,fence`, plan.ID).Scan(&task.Lease.ID, &task.Lease.Fence)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func assertSiteScheduleReadBudgets(t *testing.T, db *sql.DB, execute controller.Execute, task controller.Task, remote string, requests *atomic.Int32) {
	t.Helper()
	execBillingSummary(t, db, `UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '1 hour'
		WHERE (provider,remote_identity,api_class)=($1,$2,'identity')`, task.Provider, remote)
	before := requests.Load()
	publish, err := execute(t.Context(), task)
	assertSiteReadDeferred(t, err)
	if publish != nil || requests.Load() != before {
		t.Fatal("identity budget was bypassed")
	}
	execBillingSummary(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	execBillingSummary(t, db, `INSERT INTO cmp_inventory_read_budgets (provider,tenant_id,account_id,api_class,schedule_kind,min_interval_ms,next_at)
		VALUES ($1,'tenant',$2,'inventory',$3,1,clock_timestamp()+interval '1 hour')`, task.Provider, task.Key.Account, task.ScheduleKind)
	publish, err = execute(t.Context(), task)
	assertSiteReadDeferred(t, err)
	if publish != nil || requests.Load()-before != 1 {
		t.Fatalf("schedule budget allowed a resource request: %d requests", requests.Load()-before)
	}
	execBillingSummary(t, db, `DELETE FROM cmp_inventory_read_budgets WHERE (provider,tenant_id,account_id,schedule_kind)=($1,'tenant',$2,$3)`,
		task.Provider, task.Key.Account, task.ScheduleKind)
	execBillingSummary(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	runSiteBudgetPlan(t, db, execute, task)

	before = requests.Load()
	task.Lease.Fence--
	publish, err = execute(t.Context(), task)
	if !errors.Is(err, inventory.ErrStale) || publish != nil || requests.Load() != before {
		t.Fatalf("old schedule lease accessed the cluster: %v", err)
	}
}

func runSiteBudgetPlan(t *testing.T, db *sql.DB, execute controller.Execute, task controller.Task) {
	t.Helper()
	publish, err := execute(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	if publish != nil {
		err = dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error { return publish(t.Context(), tx) })
		if err != nil {
			t.Fatal(err)
		}
	}
}
