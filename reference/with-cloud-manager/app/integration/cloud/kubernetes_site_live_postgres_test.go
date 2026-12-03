package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const liveKubernetesFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE"
const liveKubernetesNamespace = "cmp-k3s-acceptance"
const liveKubernetesAnchor = "cmp-k3s-acceptance-anchor"
const liveKubernetesWorkload = "acceptance-scale"

type liveKubernetesFixture struct {
	Reader      kubernetes.Config `json:"reader"`
	WriterToken string            `json:"writer_token"`
	GitVersion  string            `json:"git_version"`
}

func TestAcceptanceLiveKubernetesSiteWorkloadScale(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	profile := cloud.KubernetesSiteProfile{Ref: "site/live-k3s-acceptance", CredentialRevision: 2, Site: localKubeSite,
		Name: "Kubernetes acceptance", Config: fixture.Reader}
	profilePath := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, profilePath, profile)
	site := prepareSiteWorkloadConnection(t, profile, profilePath, "scale", fixture.WriterToken)
	items := readSiteWorkloads(t, site.api, siteWorkloadURL(profile.IdentityUID), http.StatusOK).Workloads
	index := slices.IndexFunc(items, func(item provider.ClusterWorkload) bool {
		return item.Kind == "Deployment" && item.Namespace == liveKubernetesNamespace && item.Name == liveKubernetesWorkload
	})
	if index < 0 || items[index].Desired == nil || *items[index].Desired != 1 || items[index].Ready == nil || *items[index].Ready != 1 {
		t.Fatal("expected the dedicated acceptance deployment with one Ready replica")
	}
	input := operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: profile.IdentityUID, Snapshot: site.snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: items[index].UID, Namespace: liveKubernetesNamespace, Kind: "Deployment", Name: liveKubernetesWorkload},
		Replicas:            new(2)}
	const allow = `{"rules":[{"region":"dev-local","action":"scale-workload"}]}`
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allow, http.StatusOK)
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	store := operations.NewStore(site.db)
	checkLiveKubernetesScalePreflight(t, store, project, site.manifest, input, fixture.GitVersion)
	op := submitSiteWorkloadOperation(t, site.api, projectBudgetRoot+"/kubernetes-workloads/scale", "live-site-scale", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	stop := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stop()
	waitLiveKubernetesScale(t, site.db, op.ID)
	assertSiteScaleApprovalEvents(t, site, op.ID)
	pitrWait(t, "two Ready Kubernetes replicas", func(ctx context.Context) (bool, error) {
		var output bytes.Buffer
		err := cloud.RunWorkloadConvergence(ctx, store, project, summaryAdmin, site.manifest, op.ID, &output)
		var report operations.WorkloadConvergenceReport
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
			return false, fmt.Errorf("read workload convergence report: %w", errors.Join(err, decodeErr))
		}
		if err != nil {
			return false, fmt.Errorf("verify live workload convergence: %v (%s)", err, report.Failure)
		}
		return report.Passed && report.KubernetesGitVersion == fixture.GitVersion &&
			report.Change.WorkloadScaleTarget == input.WorkloadScaleTarget && report.Observation != nil &&
			report.Observation.Matches("Deployment", 2), nil
	})
}

func waitLiveKubernetesScale(t *testing.T, db *sql.DB, operation string) {
	t.Helper()
	pitrWait(t, "live Kubernetes scale operation to settle", func(ctx context.Context) (bool, error) {
		var status, reason, taskStatus string
		err := db.QueryRowContext(ctx, `SELECT o.status,COALESCE(o.outcome_reason,''),t.status FROM cmp_instance_operations o
			JOIN cmp_operation_tasks t ON o.operation_id=t.id WHERE o.operation_id=$1`, operation).
			Scan(&status, &reason, &taskStatus)
		if err != nil {
			return false, err
		}
		if taskStatus == "done" && (status != "succeeded" || reason != "workload_scale_observed") {
			t.Fatalf("live Kubernetes scale failed: %s (%s)", status, reason)
		}
		return status == "succeeded" && taskStatus == "done", nil
	})
}

func loadLiveKubernetesFixture(t *testing.T) liveKubernetesFixture {
	t.Helper()
	path := os.Getenv(liveKubernetesFixtureEnv)
	if path == "" {
		t.Skip("no dedicated live Kubernetes test fixture configured")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("live Kubernetes acceptance requires the PostgreSQL test database")
	}
	var f liveKubernetesFixture
	if err := cloud.LoadPrivateProfile(path, &f); err != nil {
		t.Fatal(err)
	}
	endpoint, err := url.Parse(f.Reader.Endpoint)
	if err != nil {
		t.Fatal("invalid live Kubernetes fixture endpoint")
	}
	ip, err := netip.ParseAddr(endpoint.Hostname())
	if err != nil || !ip.IsLoopback() || endpoint.Scheme != "https" ||
		f.Reader.IdentityNamespace != liveKubernetesAnchor || !slices.Equal(f.Reader.Namespaces, []string{liveKubernetesNamespace}) ||
		f.WriterToken == "" || f.WriterToken == f.Reader.Token || !provider.ValidKubernetesGitVersion(f.GitVersion) {
		t.Fatal("live Kubernetes acceptance requires an isolated loopback fixture with dedicated reader and writer identities")
	}
	return f
}

func checkLiveKubernetesScalePreflight(t *testing.T, store operations.Store, project identity.Scope, profiles string,
	input operations.WorkloadScaleInput, version string,
) {
	t.Helper()
	request := struct {
		operations.WorkloadScaleInput
		OwnershipRevision int64 `json:"ownership_revision"`
	}{input, 3}
	var output bytes.Buffer
	err := cloud.RunWorkloadScalePreflight(t.Context(), store, project, summaryAdmin, profiles, workloadScaleBody(t, request), &output)
	var report operations.WorkloadScalePreflightReport
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || err != nil || !report.Passed || report.KubernetesGitVersion != version {
		t.Fatalf("live Kubernetes scale preflight failed: check=%s failure=%s error=%v", report.Check, report.Failure, err)
	}
}
