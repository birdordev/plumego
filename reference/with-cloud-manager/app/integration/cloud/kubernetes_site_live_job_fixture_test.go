package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"with-cloud-manager/internal/provider"
)

const liveBatchCronJob = "acceptance-batch"

func readLiveBatchOwner(t *testing.T, reader liveKubernetesReader) provider.CronJobOwner {
	t.Helper()
	var doc struct {
		Kind     string
		Metadata struct {
			Name, UID string
			Labels    map[string]string
		}
		Spec struct{ Suspend bool }
	}
	err := json.Unmarshal(reader.read(t, liveBatchPath("cronjobs", liveBatchCronJob), http.StatusOK), &doc)
	if err != nil || doc.Kind != "CronJob" || doc.Metadata.Name != liveBatchCronJob || !provider.ValidWorkloadUID(doc.Metadata.UID) ||
		doc.Metadata.Labels["app.kubernetes.io/managed-by"] != "plumego-acceptance" || !doc.Spec.Suspend {
		t.Fatalf("缺少已暂停的专用 CronJob，错误 %v", err)
	}
	return provider.CronJobOwner{UID: doc.Metadata.UID, Name: doc.Metadata.Name}
}

func createLiveBatchJob(t *testing.T, reader liveKubernetesReader, token string, owner provider.CronJobOwner, name, command string) string {
	t.Helper()
	spec := map[string]any{
		"backoffLimit": 0,
		"template": map[string]any{"spec": map[string]any{
			"restartPolicy": "Never",
			"containers": []map[string]any{{
				"name": "task", "image": "busybox:1.36.1", "command": []string{"sh", "-c", command},
			}},
		}},
	}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{"name": name, "namespace": liveKubernetesNamespace, "ownerReferences": []map[string]any{{
			"apiVersion": "batch/v1", "kind": "CronJob", "name": owner.Name, "uid": owner.UID, "controller": true,
		}}},
		"spec": spec,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := newLiveBatchRequest(t, reader, token, http.MethodPost, liveBatchPath("jobs", ""), body)
	res, err := reader.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var result struct{ Metadata struct{ UID string } }
	if res.StatusCode != http.StatusCreated || json.NewDecoder(res.Body).Decode(&result) != nil || !provider.ValidWorkloadUID(result.Metadata.UID) {
		t.Fatalf("无法创建专用测试 Job，状态 %d", res.StatusCode)
	}
	return result.Metadata.UID
}

func waitLiveBatchJob(t *testing.T, reader liveKubernetesReader, name, condition string) {
	t.Helper()
	pitrWait(t, condition, func(context.Context) (bool, error) {
		var result struct {
			Status struct {
				Conditions []struct{ Type, Status string }
			}
		}
		if err := json.Unmarshal(reader.read(t, liveBatchPath("jobs", name), http.StatusOK), &result); err != nil {
			return false, err
		}
		for _, item := range result.Status.Conditions {
			if item.Type == condition && item.Status == "True" {
				return true, nil
			}
		}
		return false, nil
	})
}

func deleteLiveBatchFailure(t *testing.T, reader liveKubernetesReader, token, uid string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": uid}})
	if err != nil {
		t.Fatal(err)
	}
	req := newLiveBatchRequest(t, reader, token, http.MethodDelete, liveBatchPath("jobs", liveJobFailure), body)
	res, err := reader.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusAccepted {
		t.Fatalf("专用失败 Job 清理返回 %d", res.StatusCode)
	}
}

func newLiveBatchRequest(t *testing.T, reader liveKubernetesReader, token, method, path string, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, reader.endpoint+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func liveBatchPath(resource, name string) string {
	base := "/apis/batch/v1/namespaces/" + liveKubernetesNamespace + "/" + resource
	if name == "" {
		return base
	}
	return base + "/" + name
}
