package cloudtest

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const liveRetainStatefulSet = "acceptance-retain"
const liveDeleteStatefulSet = "acceptance-delete"

func TestAcceptanceLiveKubernetesSiteStatefulSetScale(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	if !fixture.VerifyStatefulSet {
		t.Skip("no dedicated StatefulSet storage fixture configured")
	}
	site := prepareLiveKubernetesScale(t, fixture)
	enableLiveKubernetesScaleToZero(t, site)
	cluster := fixture.Reader.IdentityUID
	workloadPath := siteWorkloadURL(cluster)
	workloads := readSiteWorkloads(t, site.api, workloadPath, http.StatusOK)
	reader := newLiveStatefulSetReader(t, fixture.Reader)
	retain := liveStatefulScaleInput(t, workloads.Workloads, cluster, workloads.Snapshot, liveRetainStatefulSet)
	reject := liveStatefulScaleInput(t, workloads.Workloads, cluster, workloads.Snapshot, liveDeleteStatefulSet)
	stopWorker := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stopWorker()

	assertLiveStatefulScaleRejected(t, site, reader, reject)

	claim := reader.claim(t, liveRetainStatefulSet)
	originalPod := reader.podUID(t, liveRetainStatefulSet)
	dataMarker := reader.marker(t, liveRetainStatefulSet)
	if dataMarker != originalPod {
		t.Fatal("expected the acceptance data volume to contain the original Pod UID")
	}
	_, stopped := runLiveKubernetesScale(t, site, retain, fixture.GitVersion, "live-stateful-stop", 1)
	reader.read(t, livePodPath(liveRetainStatefulSet), http.StatusNotFound)
	if atStop := reader.claim(t, liveRetainStatefulSet); atStop != claim {
		t.Fatal("scaling to zero changed the bound PVC")
	}
	retain.Snapshot = nextLiveKubernetesSnapshot(t, site, workloadPath, retain.Snapshot)
	retain.Replicas = new(1)
	op, restored := runLiveKubernetesScale(t, site, retain, fixture.GitVersion, "live-stateful-restore", 0)
	if !op.CreatedAt.After(stopped.CheckedAt) || restored.Observation.Generation <= stopped.Observation.Generation {
		t.Fatal("StatefulSet restoration did not follow the completed stop observation")
	}
	if reader.podUID(t, liveRetainStatefulSet) == originalPod || reader.claim(t, liveRetainStatefulSet) != claim ||
		reader.marker(t, liveRetainStatefulSet) != dataMarker {
		t.Fatal("the replacement StatefulSet Pod did not recover the original data on the same PVC")
	}
}

func liveStatefulScaleInput(t *testing.T, items []provider.ClusterWorkload, cluster, snapshot, name string) operations.WorkloadScaleInput {
	t.Helper()
	index := slices.IndexFunc(items, func(item provider.ClusterWorkload) bool {
		return item.Kind == "StatefulSet" && item.Name == name && item.Namespace == liveKubernetesNamespace
	})
	if index < 0 || items[index].Desired == nil || *items[index].Desired != 1 || items[index].Ready == nil || *items[index].Ready != 1 {
		t.Fatalf("expected one ready replica of %s", name)
	}
	return operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: cluster, Snapshot: snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{Kind: "StatefulSet", Namespace: liveKubernetesNamespace, Name: name, UID: items[index].UID},
		Replicas:            new(0)}
}

func assertLiveStatefulScaleRejected(t *testing.T, site siteWriteFixture, reader liveStatefulSetReader, input operations.WorkloadScaleInput) {
	t.Helper()
	claim, pod := reader.claim(t, input.Name), reader.podUID(t, input.Name)
	report, err := readLiveKubernetesScalePreflight(t, site, input)
	if err == nil || report.Passed || report.Failure != provider.WorkloadScaleVolumeRetentionUnsafe {
		t.Fatalf("live StatefulSet with a Delete policy should fail preflight: failure=%s error=%v", report.Failure, err)
	}
	op := submitSiteWorkloadOperation(t, site.api, projectBudgetRoot+"/kubernetes-workloads/scale", "live-stateful-unsafe", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	waitLiveKubernetesScale(t, site.db, op.ID, "failed", string(provider.WorkloadScaleVolumeRetentionUnsafe))
	var events operations.EventPage
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, site.api, http.MethodGet,
		projectBudgetRoot+"/operations/"+op.ID+"/events", summaryAdmin, "", "", nil, http.StatusOK), &events)
	if events.HasMore || len(events.Events) == 0 || events.Events[len(events.Events)-1].Status != "failed" ||
		slices.ContainsFunc(events.Events, func(event operations.OperationEvent) bool { return event.Status == "applying" }) ||
		reader.claim(t, input.Name) != claim || reader.podUID(t, input.Name) != pod {
		t.Fatal("unsafe StatefulSet scaling reached dispatch or changed Kubernetes objects")
	}
}

type liveStatefulSetReader struct {
	client   *http.Client
	endpoint string
	token    string
}

func newLiveStatefulSetReader(t *testing.T, cfg kubernetes.Config) liveStatefulSetReader {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(cfg.CA)) {
		t.Fatal("invalid test cluster CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return liveStatefulSetReader{client: client, endpoint: strings.TrimSuffix(cfg.Endpoint, "/"), token: cfg.Token}
}

type liveStatefulClaim struct {
	Metadata struct {
		UID               string     `json:"uid"`
		DeletionTimestamp *time.Time `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		VolumeName string `json:"volumeName"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

func (r liveStatefulSetReader) claim(t *testing.T, workload string) liveStatefulClaim {
	t.Helper()
	path := "/api/v1/namespaces/" + liveKubernetesNamespace + "/persistentvolumeclaims/data-" + workload + "-0"
	var claim liveStatefulClaim
	if err := json.Unmarshal(r.read(t, path, http.StatusOK), &claim); err != nil ||
		claim.Metadata.UID == "" || claim.Metadata.DeletionTimestamp != nil || claim.Spec.VolumeName == "" || claim.Status.Phase != "Bound" {
		t.Fatalf("StatefulSet %s has no stable bound claim: %v", workload, err)
	}
	return claim
}

func (r liveStatefulSetReader) podUID(t *testing.T, workload string) string {
	t.Helper()
	var pod struct {
		Metadata struct {
			UID string `json:"uid"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(r.read(t, livePodPath(workload), http.StatusOK), &pod); err != nil || pod.Metadata.UID == "" {
		t.Fatalf("StatefulSet %s has no live Pod UID: %v", workload, err)
	}
	return pod.Metadata.UID
}

func (r liveStatefulSetReader) marker(t *testing.T, workload string) string {
	t.Helper()
	return strings.TrimSpace(string(r.read(t, livePodPath(workload)+"/log?container=data", http.StatusOK)))
}

func livePodPath(workload string) string {
	return "/api/v1/namespaces/" + liveKubernetesNamespace + "/pods/" + workload + "-0"
}

func (r liveStatefulSetReader) read(t *testing.T, path string, status int) []byte {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, r.endpoint+path, nil)
	if err != nil {
		t.Fatal("invalid Kubernetes test read")
	}
	request.Header.Set("Authorization", "Bearer "+r.token)
	response, err := r.client.Do(request)
	if err != nil {
		t.Fatalf("Kubernetes test read %s failed: %v", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != status {
		t.Fatalf("Kubernetes test read %s returned %d, expected %d", path, response.StatusCode, status)
	}
	const maxBody = 64 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		t.Fatalf("invalid Kubernetes test read body at %s: %v", path, err)
	}
	return body
}
