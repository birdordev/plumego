package cloudtest

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func TestAcceptanceKubernetesSiteWorkloadWriteGuard(t *testing.T) {
	for _, action := range []string{"scale", "restart"} {
		t.Run(action+"/version drift", func(t *testing.T) {
			testSiteWorkloadWriteGuard(t, action, false, "v1.31.5+k3s2")
		})
		t.Run(action+"/rollout revoked", func(t *testing.T) {
			testSiteWorkloadWriteGuard(t, action, true, siteWorkloadGitVersion)
		})
	}
	t.Run("scale/invalid live version", func(t *testing.T) {
		testSiteWorkloadWriteGuard(t, "scale", false, "")
	})
}

func testSiteWorkloadWriteGuard(t *testing.T, action string, revoke bool, reportedVersion string) {
	t.Helper()
	reached, proceed := make(chan struct{}), make(chan struct{})
	var checking atomic.Bool
	collector := &workloadFixture{siteVersion: func(r *http.Request) string {
		if !checking.CompareAndSwap(true, false) {
			return siteWorkloadGitVersion
		}
		close(reached)
		select {
		case <-proceed:
		case <-r.Context().Done():
		}
		return reportedVersion
	}}
	var calls func() int
	if action == "scale" {
		fixture := &scaleFixture{}
		collector.mutation = func(w http.ResponseWriter, r *http.Request) bool { return fixture.serve(t, w, r) }
		calls = func() int { return int(fixture.writes.Load()) }
	} else {
		fixture := &restartFixture{kind: "Deployment", resource: "deployments", generation: 7, ready: true}
		collector.alternateBearer = restartWriterBearer
		collector.mutation = func(w http.ResponseWriter, r *http.Request) bool { return fixture.serve(t, w, r) }
		calls = func() int {
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			return fixture.patchCalls
		}
	}
	site := prepareSiteWorkloadWriter(t, collector, action)
	var input any = operations.WorkloadRestartInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
		Snapshot: site.snapshot, WorkloadScaleTarget: siteWorkloadTarget()}
	if action == "scale" {
		input = operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
			Snapshot: site.snapshot, WorkloadScaleTarget: siteWorkloadTarget(), Replicas: new(4)}
	}
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`,
		`{"rules":[{"region":"dev-local","action":"`+action+`-workload"}]}`, http.StatusOK)
	op := submitSiteWorkloadOperation(t, site.api, projectBudgetRoot+"/kubernetes-workloads/"+action, "site-write-guard", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	checking.Store(true)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	func() {
		defer close(proceed)
		select {
		case <-reached:
		case <-time.After(10 * time.Second):
			t.Fatal("the worker did not verify the live version before the Kubernetes write")
		}
		var phase string
		if err := site.db.QueryRowContext(t.Context(), `SELECT status FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&phase); err != nil || phase != "applying" {
			t.Fatalf("remote version check did not occur after durable dispatch registration: %q, %v", phase, err)
		}
		if revoke {
			scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"1"`, `{"rules":[]}`, http.StatusOK)
		}
	}()
	want := "workload_" + action + "_rejected"
	if revoke {
		want = "dispatch_unavailable"
	}
	if reason := waitWorkloadScale(t, site.db, op.ID, "failed"); reason != want || calls() != 0 {
		t.Fatalf("blocked write outcome: reason=%q, writes=%d, want reason %q and zero writes", reason, calls(), want)
	}
}
