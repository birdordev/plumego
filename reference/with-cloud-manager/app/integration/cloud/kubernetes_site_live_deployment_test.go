package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"with-cloud-manager/internal/provider"
)

const liveDeploymentCollection = "/apis/apps/v1/namespaces/" + liveKubernetesNamespace + "/deployments"

func waitLiveDeploymentReady(t *testing.T, reader liveKubernetesReader, replicas int) provider.WorkloadScaleTarget {
	t.Helper()
	target := provider.WorkloadScaleTarget{Kind: "Deployment", Name: liveKubernetesWorkload, Namespace: liveKubernetesNamespace}
	path := liveDeploymentCollection + "/" + target.Name
	pitrWait(t, fmt.Sprintf("live Deployment with %d ready replicas", replicas), func(context.Context) (bool, error) {
		var deployment struct {
			Metadata struct {
				UID        string `json:"uid"`
				Generation int64  `json:"generation"`
			} `json:"metadata"`
			Spec struct {
				Replicas int `json:"replicas"`
			} `json:"spec"`
			Status struct {
				ObservedGeneration int64 `json:"observedGeneration"`
				ReadyReplicas      int   `json:"readyReplicas"`
				Replicas           int   `json:"replicas"`
			} `json:"status"`
		}
		if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &deployment); err != nil {
			return false, err
		}
		target.UID = deployment.Metadata.UID
		return target.Valid() && deployment.Metadata.Generation > 0 && deployment.Status.ObservedGeneration >= deployment.Metadata.Generation &&
			deployment.Spec.Replicas == replicas && deployment.Status.Replicas == replicas && deployment.Status.ReadyReplicas == replicas, nil
	})
	return target
}

func changeLiveDeploymentReplicas(t *testing.T, reader liveKubernetesReader, token string, replicas int) {
	t.Helper()
	path := liveDeploymentCollection + "/" + liveKubernetesWorkload + "/scale"
	var scale struct {
		Kind       string          `json:"kind"`
		APIVersion string          `json:"apiVersion"`
		Metadata   json.RawMessage `json:"metadata"`
		Spec       struct {
			Replicas int `json:"replicas"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &scale); err != nil || len(scale.Metadata) == 0 {
		t.Fatal("could not read the acceptance Deployment scale")
	}
	scale.Spec.Replicas = replicas
	body, err := json.Marshal(scale)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, reader.endpoint+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := reader.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("acceptance Deployment scale update returned HTTP %d", response.StatusCode)
	}
}
