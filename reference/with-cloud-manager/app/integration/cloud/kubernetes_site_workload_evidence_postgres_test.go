package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceKubernetesSiteWorkloadScalePreflight(t *testing.T) {
	const driftedVersion = "v1.31.4+k3s2"
	const reviewPath = "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews"
	var reads, reviews, changeOnRead atomic.Int32
	var blockReview atomic.Pointer[sql.DB]
	fixture := &scaleFixture{}
	collector := &workloadFixture{
		siteVersion: func(*http.Request) string {
			if db := blockReview.Swap(nil); db != nil {
				if _, err := db.ExecContext(t.Context(), `UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '1 hour'
					WHERE provider='kubernetes-site' AND account_id='dev-kube' AND api_class='control-read'`); err != nil {
					t.Error(err)
				}
			}
			if reads.Add(1) == changeOnRead.Load() {
				return driftedVersion
			}
			return siteWorkloadGitVersion
		},
		mutation: func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != reviewPath {
				return fixture.serve(t, w, r)
			}
			reviews.Add(1)
			writeWorkloadScaleAccessReview(t, w, r, nil)
			return true
		},
	}
	site := prepareSiteWorkloadWriter(t, collector, "scale")
	input := struct {
		operations.WorkloadScaleInput
		OwnershipRevision int64 `json:"ownership_revision"`
	}{operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid", Snapshot: site.snapshot,
		WorkloadScaleTarget: siteWorkloadTarget(), Replicas: new(4)}, 3}
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	store := operations.NewStore(site.db)
	for _, tc := range []struct {
		name, check              string
		changeOn, reads, reviews int32
	}{
		{name: "pinned site version", check: "update_authorization", reads: 2, reviews: 1},
		{name: "site already upgraded", check: "cluster_version", changeOn: 1, reads: 1},
		{name: "site upgraded during review", check: "cluster_version", changeOn: 2, reads: 2, reviews: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads.Store(0)
			reviews.Store(0)
			changeOnRead.Store(tc.changeOn)
			var output bytes.Buffer
			err := cloud.RunWorkloadScalePreflight(t.Context(), store, project, summaryAdmin, site.manifest, workloadScaleBody(t, input), &output)
			var report operations.WorkloadScalePreflightReport
			wantPass := tc.changeOn == 0
			if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || (err == nil) != wantPass ||
				report.Passed != wantPass || report.Check != tc.check || reads.Load() != tc.reads || reviews.Load() != tc.reviews || fixture.writes.Load() != 0 {
				t.Fatalf("preflight: %+v, reads=%d, reviews=%d, decode=%v, run=%v", report, reads.Load(), reviews.Load(), decodeErr, err)
			}
			if wantPass {
				if report.KubernetesGitVersion != siteWorkloadGitVersion || report.ClusterVersion == nil || report.ClusterVersion.Version != siteWorkloadGitVersion {
					t.Fatalf("live version evidence missing: %+v", report)
				}
			} else if report.Failure != provider.PreconditionFailed || report.KubernetesGitVersion != "" {
				t.Fatalf("unverified live version was reported as evidence: %+v", report)
			}
		})
	}
	execBillingSummary(t, site.db, `INSERT INTO cmp_cloud_read_budgets(provider,tenant_id,account_id,api_class,min_interval_ms)
		VALUES ('kubernetes-site','tenant','dev-kube','control-read',1)`)
	reads.Store(0)
	reviews.Store(0)
	changeOnRead.Store(0)
	blockReview.Store(site.db)
	var limited bytes.Buffer
	err := cloud.RunWorkloadScalePreflight(t.Context(), store, project, summaryAdmin, site.manifest, workloadScaleBody(t, input), &limited)
	var report operations.WorkloadScalePreflightReport
	if decodeErr := json.Unmarshal(limited.Bytes(), &report); decodeErr != nil || err == nil || report.Passed ||
		report.Failure != provider.Throttled || report.Check != "update_authorization" || reviews.Load() != 0 || reads.Load() != 1 {
		t.Fatalf("access review bypassed its shared budget: %+v, versions=%d reviews=%d decode=%v error=%v",
			report, reads.Load(), reviews.Load(), decodeErr, err)
	}
	execBillingSummary(t, site.db, `DELETE FROM cmp_cloud_read_budgets WHERE provider='kubernetes-site' AND account_id='dev-kube'`)

	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`,
		`{"rules":[{"region":"dev-local","action":"scale-workload"}]}`, http.StatusOK)
	clearKubernetesSiteInventoryVersion(t, site)
	var output bytes.Buffer
	before := reads.Load()
	if err := cloud.RunWorkloadScalePreflight(t.Context(), store, project, summaryAdmin, site.manifest, workloadScaleBody(t, input), &output); err == nil || output.Len() != 0 || reads.Load() != before {
		t.Fatal("unversioned inventory reached the live preflight")
	}
	workloadScaleHTTP(t, site.api, http.MethodPost, projectBudgetRoot+"/kubernetes-workloads/scale", summaryAdmin,
		"scale-unversioned-site", site.version, input.WorkloadScaleInput, http.StatusPreconditionFailed)
}

func clearKubernetesSiteInventoryVersion(t *testing.T, site siteWriteFixture) {
	t.Helper()
	execBillingSummary(t, site.db, `UPDATE cmp_inventory_objects SET kubernetes_cluster=kubernetes_cluster-'version' WHERE external_id='anchor-uid'`)
}

func readKubernetesSiteRestartVersionEvidence(t *testing.T, site siteWriteFixture, id string) (operations.WorkloadRestartEvidenceReport, error) {
	t.Helper()
	var output bytes.Buffer
	err := cloud.RunWorkloadRestartEvidence(t.Context(), operations.NewStore(site.db), identity.Scope{Tenant: "tenant", Project: "finance"},
		summaryAdmin, site.manifest, id, &output)
	var report operations.WorkloadRestartEvidenceReport
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
		t.Fatalf("read restart report: %v (%v)", decodeErr, err)
	}
	return report, err
}
