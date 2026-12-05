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
	Reader               kubernetes.Config                 `json:"reader"`
	WriterToken          string                            `json:"writer_token"`
	WriterServiceAccount *kubernetes.ServiceAccountBinding `json:"writer_service_account,omitempty"`
	RestartWriter        string                            `json:"restart_writer_token,omitempty"`
	NodeReader           string                            `json:"node_reader_token,omitempty"`
	NodeWriter           string                            `json:"node_writer_token,omitempty"`
	DrainReader          string                            `json:"drain_reader_token,omitempty"`
	DrainWriter          string                            `json:"drain_writer_token,omitempty"`
	NodeReaderAccount    *kubernetes.ServiceAccountBinding `json:"node_reader_service_account,omitempty"`
	NodeWriterAccount    *kubernetes.ServiceAccountBinding `json:"node_writer_service_account,omitempty"`
	DrainReaderAccount   *kubernetes.ServiceAccountBinding `json:"drain_reader_service_account,omitempty"`
	DrainWriterAccount   *kubernetes.ServiceAccountBinding `json:"drain_writer_service_account,omitempty"`
	GitVersion           string                            `json:"git_version"`
	VerifyStatefulSet    bool                              `json:"verify_statefulset,omitempty"`
	VerifyWatch          bool                              `json:"verify_watch,omitempty"`
}

func TestAcceptanceLiveKubernetesSiteWorkloadScale(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	site := prepareLiveKubernetesScale(t, fixture)
	cluster := fixture.Reader.IdentityUID
	workloadPath := siteWorkloadURL(cluster)
	items := readSiteWorkloads(t, site.api, workloadPath, http.StatusOK).Workloads
	index := slices.IndexFunc(items, func(item provider.ClusterWorkload) bool {
		return item.Kind == "Deployment" && item.Namespace == liveKubernetesNamespace && item.Name == liveKubernetesWorkload
	})
	if index < 0 || items[index].Desired == nil || *items[index].Desired != 1 || items[index].Ready == nil || *items[index].Ready != 1 {
		t.Fatal("expected the dedicated acceptance deployment with one Ready replica")
	}
	input := operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: cluster, Snapshot: site.snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: items[index].UID, Namespace: liveKubernetesNamespace, Kind: "Deployment", Name: liveKubernetesWorkload},
		Replicas:            new(2)}
	stopWorker := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stopWorker()

	_, enlarged := runLiveKubernetesScale(t, site, input, fixture.GitVersion, "live-site-scale-up", 1)
	enableLiveKubernetesScaleToZero(t, site)

	input.Snapshot = nextLiveKubernetesSnapshot(t, site, workloadPath, input.Snapshot)
	input.Replicas = new(0)
	stopOp, stopped := runLiveKubernetesScale(t, site, input, fixture.GitVersion, "live-site-scale-zero", 2)
	if stopped.Observation.Generation <= enlarged.Observation.Generation {
		t.Fatal("scaling to zero did not advance the live controller generation")
	}
	input.Snapshot = nextLiveKubernetesSnapshot(t, site, workloadPath, input.Snapshot)
	input.Replicas = new(2)
	restoreOp, restored := runLiveKubernetesScale(t, site, input, fixture.GitVersion, "live-site-restore", 0)
	if restored.Admission.Snapshot == stopped.Admission.Snapshot ||
		restored.Admission.CredentialRevision != stopped.Admission.CredentialRevision ||
		restored.Admission.OwnershipRevision != stopped.Admission.OwnershipRevision ||
		!restoreOp.CreatedAt.After(stopped.CheckedAt) || restored.Observation.Generation <= stopped.Observation.Generation {
		t.Fatalf("restoration %s did not preserve the approved scale-to-zero evidence for %s", restoreOp.ID, stopOp.ID)
	}

	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	var obsolete bytes.Buffer
	if err := cloud.RunWorkloadConvergence(t.Context(), operations.NewStore(site.db), project, summaryAdmin,
		site.manifest, stopOp.ID, &obsolete); err == nil || obsolete.Len() != 0 {
		t.Fatal("stop convergence could be collected after the workload was restored")
	}
}

func prepareLiveKubernetesScale(t *testing.T, fixture liveKubernetesFixture) siteWriteFixture {
	t.Helper()
	return prepareLiveKubernetesWrite(t, fixture.Reader, "scale", fixture.WriterToken)
}

func prepareLiveKubernetesWrite(t *testing.T, reader kubernetes.Config, action, token string) siteWriteFixture {
	t.Helper()
	profile := cloud.KubernetesSiteProfile{Ref: "site/live-k3s-acceptance", CredentialRevision: 2, Site: localKubeSite,
		Name: "Kubernetes acceptance", Config: reader}
	profilePath := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, profilePath, profile)
	site := prepareSiteWorkloadConnection(t, profile, profilePath, action, token, nil)
	allowLiveKubernetesWrite(t, site, action+"-workload")
	return site
}

func allowLiveKubernetesWrite(t *testing.T, site siteWriteFixture, action string) {
	t.Helper()
	allow := fmt.Sprintf(`{"rules":[{"region":%q,"action":%q}]}`, localKubeSite, action)
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`, allow, http.StatusOK)
}

func enableLiveKubernetesScaleToZero(t *testing.T, site siteWriteFixture) {
	t.Helper()
	var writer cloud.WorkloadScaleProfile
	if err := cloud.LoadPrivateProfile(site.writerPath, &writer); err != nil {
		t.Fatal(err)
	}
	writer.AllowScaleToZero = true
	saveWorkloadProfile(t, site.writerPath, writer)
}

func nextLiveKubernetesSnapshot(t *testing.T, site siteWriteFixture, path, previous string) string {
	t.Helper()
	next := readSiteWorkloads(t, site.api, path, http.StatusOK).Snapshot
	if next == "" || next == previous {
		t.Fatal("the previous scale operation did not publish a fresh admission snapshot")
	}
	return next
}

func runLiveKubernetesScale(t *testing.T, site siteWriteFixture, input operations.WorkloadScaleInput,
	gitVersion, key string, current int,
) (operations.Operation, operations.WorkloadConvergenceReport) {
	t.Helper()
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	store := operations.NewStore(site.db)
	change := provider.WorkloadScaleChange{WorkloadScaleTarget: input.WorkloadScaleTarget, Current: current, Desired: *input.Replicas}
	preflight, err := readLiveKubernetesScalePreflight(t, site, input)
	if err != nil || !preflight.Passed || preflight.KubernetesGitVersion != gitVersion ||
		preflight.Snapshot != input.Snapshot || !preflight.Change.Matches(change) {
		t.Fatalf("live Kubernetes scale preflight failed: check=%s failure=%s error=%v", preflight.Check, preflight.Failure, err)
	}
	op := submitSiteWorkloadOperation(t, site.api, projectBudgetRoot+"/kubernetes-workloads/scale", key, site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	waitLiveKubernetesOperation(t, site.db, op.ID, "succeeded", "workload_scale_observed")
	assertSiteWorkloadApprovalEvents(t, site, op.ID)
	var result operations.WorkloadConvergenceReport
	pitrWait(t, fmt.Sprintf("live Kubernetes to converge from %d to %d replicas", change.Current, change.Desired), func(ctx context.Context) (bool, error) {
		var output bytes.Buffer
		err := cloud.RunWorkloadConvergence(ctx, store, project, summaryAdmin, site.manifest, op.ID, &output)
		var report operations.WorkloadConvergenceReport
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
			return false, fmt.Errorf("read workload convergence report: %w", errors.Join(err, decodeErr))
		}
		if err != nil {
			return false, fmt.Errorf("verify live workload convergence: %v (%s)", err, report.Failure)
		}
		if !report.Passed || report.KubernetesGitVersion != gitVersion || !report.Change.Matches(change) ||
			report.Admission.Snapshot != input.Snapshot || report.Observation == nil ||
			!report.Observation.Matches(input.Kind, change.Desired) {
			return false, errors.New("live Kubernetes convergence did not match the admitted change")
		}
		result = report
		return true, nil
	})
	return op, result
}

func waitLiveKubernetesOperation(t *testing.T, db *sql.DB, operation, expectedStatus, expectedReason string) {
	t.Helper()
	pitrWait(t, "live Kubernetes workload operation to settle", func(ctx context.Context) (bool, error) {
		var status, reason, taskStatus string
		err := db.QueryRowContext(ctx, `SELECT o.status,COALESCE(o.outcome_reason,''),t.status FROM cmp_instance_operations o
			JOIN cmp_operation_tasks t ON o.operation_id=t.id WHERE o.operation_id=$1`, operation).
			Scan(&status, &reason, &taskStatus)
		if err != nil {
			return false, err
		}
		if taskStatus == "done" && (status != expectedStatus || reason != expectedReason) {
			t.Fatalf("live Kubernetes operation expected %s (%s), got %s (%s)", expectedStatus, expectedReason, status, reason)
		}
		return taskStatus == "done", nil
	})
}

func loadLiveKubernetesFixture(t *testing.T) liveKubernetesFixture {
	t.Helper()
	path := os.Getenv(liveKubernetesFixtureEnv)
	if path == "" {
		t.Skip("no dedicated live Kubernetes test fixture configured")
	}
	return readLiveKubernetesFixture(t, path)
}

func readLiveKubernetesFixture(t *testing.T, path string) liveKubernetesFixture {
	t.Helper()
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

func readLiveKubernetesScalePreflight(t *testing.T, site siteWriteFixture, input operations.WorkloadScaleInput) (operations.WorkloadScalePreflightReport, error) {
	t.Helper()
	request := struct {
		operations.WorkloadScaleInput
		OwnershipRevision int64 `json:"ownership_revision"`
	}{input, 3}
	project := identity.Scope{Tenant: "tenant", Project: "finance"}
	var output bytes.Buffer
	err := cloud.RunWorkloadScalePreflight(t.Context(), operations.NewStore(site.db), project, summaryAdmin,
		site.manifest, workloadScaleBody(t, request), &output)
	var report operations.WorkloadScalePreflightReport
	decodeErr := json.Unmarshal(output.Bytes(), &report)
	return report, errors.Join(err, decodeErr)
}
