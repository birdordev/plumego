package cloudtest

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func TestAcceptanceLiveKubernetesSiteWorkloadRestart(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	if fixture.RestartWriter == "" {
		t.Skip("no dedicated restart identity configured for the live cluster")
	}
	if fixture.RestartWriter == fixture.Reader.Token || fixture.RestartWriter == fixture.WriterToken {
		t.Fatal("live Kubernetes restart requires a dedicated writer identity")
	}
	t.Run("deployment", func(t *testing.T) {
		runLiveKubernetesRestart(t, fixture, liveKubernetesWorkload, "Deployment", "deployments")
	})
	if fixture.VerifyStatefulSet {
		t.Run("statefulset", func(t *testing.T) {
			reader := newLiveKubernetesReader(t, fixture.Reader)
			claim := reader.claim(t, liveRetainStatefulSet)
			marker := reader.marker(t, liveRetainStatefulSet)
			if marker == "" {
				t.Fatal("expected a marker in the StatefulSet PVC before restart")
			}
			runLiveKubernetesRestart(t, fixture, liveRetainStatefulSet, "StatefulSet", "statefulsets")
			if reader.claim(t, liveRetainStatefulSet) != claim || reader.marker(t, liveRetainStatefulSet) != marker {
				t.Fatal("rolling restart changed the StatefulSet claim or its stored data")
			}
		})
	}
}

func runLiveKubernetesRestart(t *testing.T, fixture liveKubernetesFixture, name, kind, resource string) {
	t.Helper()
	reader := newLiveKubernetesReader(t, fixture.Reader)
	originalPod := liveRestartPodUID(t, reader, name)
	targetPath := "/apis/apps/v1/namespaces/" + liveKubernetesNamespace + "/" + resource + "/" + name
	config, wire := liveRestartResponseLoss(t, fixture.Reader, reader.client.Transport, targetPath)
	site := prepareLiveKubernetesWrite(t, config, "restart", fixture.RestartWriter)
	cluster := config.IdentityUID
	items := readSiteWorkloads(t, site.api, siteWorkloadURL(cluster), http.StatusOK).Workloads
	index := slices.IndexFunc(items, func(item provider.ClusterWorkload) bool {
		return item.Kind == kind && item.Name == name && item.Namespace == liveKubernetesNamespace
	})
	if index < 0 || items[index].Desired == nil || *items[index].Desired != 1 ||
		items[index].Ready == nil || *items[index].Ready != 1 || items[index].Generation < 1 {
		t.Fatalf("expected %s %s with a single ready replica", kind, name)
	}
	change := provider.WorkloadRestartChange{WorkloadScaleTarget: provider.WorkloadScaleTarget{
		Kind: kind, Namespace: liveKubernetesNamespace, Name: name, UID: items[index].UID,
	}, Generation: items[index].Generation, Replicas: 1}
	input := operations.WorkloadRestartInput{Account: localKubeAccount, Region: localKubeSite, AssetID: cluster,
		Snapshot: site.snapshot, WorkloadScaleTarget: change.WorkloadScaleTarget}
	op := submitSiteWorkloadOperation(t, site.api, projectBudgetRoot+"/kubernetes-workloads/restart",
		"live-site-restart", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, summaryAdmin, http.StatusForbidden)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	stopWorker := startWorkloadScaleWorker(t, site.db, site.manifest)
	defer stopWorker()
	waitWorkloadScale(t, site.db, op.ID, "observing")
	if wire.dropped.Load() != 1 {
		t.Fatal("the test did not discard a successful upstream PATCH response")
	}
	if err := os.Remove(site.writerPath); err != nil {
		t.Fatal(err)
	}
	waitLiveKubernetesOperation(t, site.db, op.ID, "succeeded", operations.WorkloadRestartConverged)
	assertSiteWorkloadApprovalEvents(t, site, op.ID)
	report, err := readKubernetesSiteRestartVersionEvidence(t, site, op.ID)
	if err != nil || !report.Passed || report.KubernetesGitVersion != fixture.GitVersion ||
		report.Intent.Snapshot != site.snapshot || report.Intent.WorkloadRestartChange != change ||
		report.Observation == nil || !report.Observation.MatchesRestart(change, op.ID) {
		t.Fatalf("real Kubernetes restart evidence did not match the admitted change: %v", err)
	}
	if wire.patches.Load() != 1 || liveRestartPodUID(t, reader, name) == originalPod {
		t.Fatal("real Kubernetes restart did not replace the Pod with a single PATCH")
	}
}

func liveRestartPodUID(t *testing.T, reader liveKubernetesReader, name string) string {
	t.Helper()
	path := "/api/v1/namespaces/" + liveKubernetesNamespace + "/pods?labelSelector=" + url.QueryEscape("app="+name)
	var list struct {
		Items []struct {
			Metadata struct {
				UID               string     `json:"uid"`
				DeletionTimestamp *time.Time `json:"deletionTimestamp"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &list); err != nil ||
		len(list.Items) != 1 || list.Items[0].Metadata.UID == "" || list.Items[0].Metadata.DeletionTimestamp != nil {
		t.Fatalf("expected exactly one active Kubernetes Pod for %s: %v", name, err)
	}
	return list.Items[0].Metadata.UID
}

type liveRestartTraffic struct {
	patches atomic.Int32
	dropped atomic.Int32
}

func liveRestartResponseLoss(t *testing.T, config kubernetes.Config, transport http.RoundTripper,
	targetPath string,
) (kubernetes.Config, *liveRestartTraffic) {
	t.Helper()
	upstream, err := url.Parse(config.Endpoint)
	if err != nil {
		t.Fatal("invalid Kubernetes acceptance endpoint")
	}
	wire := new(liveRestartTraffic)
	drop := errors.New("discard the accepted restart response")
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(req *httputil.ProxyRequest) { req.SetURL(upstream) },
		Transport: transport,
		ModifyResponse: func(response *http.Response) error {
			if response.Request.Method == http.MethodPatch && response.StatusCode == http.StatusOK &&
				wire.dropped.CompareAndSwap(0, 1) {
				return drop
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, drop) {
				panic(http.ErrAbortHandler)
			}
			http.Error(w, "Kubernetes test upstream unavailable", http.StatusBadGateway)
		},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			wire.patches.Add(1)
			if r.URL.Path != targetPath {
				t.Error("restart attempted to patch an unexpected Kubernetes object")
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	config.Endpoint = server.URL
	config.CA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return config, wire
}
