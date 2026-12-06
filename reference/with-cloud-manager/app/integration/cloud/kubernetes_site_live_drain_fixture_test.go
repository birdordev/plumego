package cloudtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"with-cloud-manager/internal/operations"
)

const liveDrainPodsPath = "/api/v1/namespaces/" + liveKubernetesNamespace + "/pods"

type liveDrainPod struct {
	Name, UID, Node, Phase string
	Ready                  bool
}

func readLiveDrainPods(t *testing.T, reader liveKubernetesReader) []liveDrainPod {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
				UID  string `json:"uid"`
			} `json:"metadata"`
			Spec struct {
				Node string `json:"nodeName"`
			} `json:"spec"`
			Status struct {
				Phase      string `json:"phase"`
				Conditions []struct {
					Type, Status string
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	path := liveDrainPodsPath + "?labelSelector=" + url.QueryEscape("app="+liveKubernetesWorkload)
	if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &list); err != nil {
		t.Fatalf("invalid live drain Pod list: %v", err)
	}
	pods := make([]liveDrainPod, 0, len(list.Items))
	for _, item := range list.Items {
		pod := liveDrainPod{Name: item.Metadata.Name, UID: item.Metadata.UID, Node: item.Spec.Node, Phase: item.Status.Phase}
		for _, condition := range item.Status.Conditions {
			if condition.Type == "Ready" {
				pod.Ready = condition.Status == "True"
			}
		}
		pods = append(pods, pod)
	}
	return pods
}

func assertLiveDrainRelocated(t *testing.T, reader liveKubernetesReader, original string) {
	t.Helper()
	pods := readLiveDrainPods(t, reader)
	if len(pods) != 2 {
		t.Fatal("expected two Pods after the verified eviction")
	}
	for _, pod := range pods {
		if pod.UID == "" || pod.UID == original || pod.Node != liveKubernetesDrainDestination || !pod.Ready {
			t.Fatal("replacement Pods were not Ready on the destination node")
		}
	}
}

func waitLiveDrainBudget(t *testing.T, reader liveKubernetesReader, healthy, allowed int) {
	t.Helper()
	path := "/apis/policy/v1/namespaces/" + liveKubernetesNamespace + "/poddisruptionbudgets/" + liveKubernetesWorkload
	pitrWait(t, fmt.Sprintf("live disruption budget with %d healthy Pods and %d allowed disruptions", healthy, allowed), func(context.Context) (bool, error) {
		var pdb struct {
			Metadata struct {
				Generation int64 `json:"generation"`
			} `json:"metadata"`
			Spec struct {
				MinAvailable int `json:"minAvailable"`
			} `json:"spec"`
			Status struct {
				ObservedGeneration int64 `json:"observedGeneration"`
				CurrentHealthy     int   `json:"currentHealthy"`
				DisruptionsAllowed int   `json:"disruptionsAllowed"`
			} `json:"status"`
		}
		err := json.Unmarshal(reader.read(t, path, http.StatusOK), &pdb)
		return err == nil && pdb.Spec.MinAvailable == 1 && pdb.Metadata.Generation > 0 &&
			pdb.Status.ObservedGeneration == pdb.Metadata.Generation && pdb.Status.CurrentHealthy == healthy &&
			pdb.Status.DisruptionsAllowed == allowed, err
	})
}

func executeLiveDrainRetry(t *testing.T, site siteWriteFixture, wire *liveKubernetesMutationTraffic, operation string, startWorker func() func()) {
	t.Helper()
	expediteWorkloadScale(t, site.db, operation)
	stop := startWorker()
	pitrWait(t, "Kubernetes accepted the second eviction", func(context.Context) (bool, error) {
		return wire.dropped.Load() == 1, nil
	})
	stop()
	waitNodeDrainStep(t, site.db, operation, 1, "armed", 2)
	if err := os.Remove(filepath.Join(filepath.Dir(site.manifest), liveDrainWriterFile)); err != nil {
		t.Fatal(err)
	}
	expediteWorkloadScale(t, site.db, operation)
	finish := startWorker()
	defer finish()
	waitLiveKubernetesOperation(t, site.db, operation, "succeeded", operations.NodeDrainObserved)
	if wire.requests.Load() != 2 || wire.throttled.Load() != 1 {
		t.Fatal("read-only recovery repeated the eviction")
	}
}
