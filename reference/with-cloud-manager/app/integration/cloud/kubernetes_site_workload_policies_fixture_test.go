package cloudtest

import (
	"net/http"
	"sync/atomic"
	"testing"
)

const workloadPoliciesBearer = "fixture-k3s-workload-policy-reader"
const workloadPolicyPrivate = "fixture-workload-policy-private"

type workloadPoliciesFixture struct {
	mode atomic.Pointer[string]
}

func (f *workloadPoliciesFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+workloadPoliciesBearer {
		fixture := siteNodeFixture{}
		fixture.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("工作负载策略盘点发出了非只读请求")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	mode := ""
	if current := f.mode.Load(); current != nil {
		mode = *current
	}
	switch r.URL.Path {
	case "/api/v1/namespaces/anchor":
		writeWorkloadFixture(t, w, map[string]any{
			"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]string{"uid": "anchor-uid", "name": "anchor"},
		})
	case "/apis/autoscaling/v2/namespaces/allowed/horizontalpodautoscalers":
		writeSiteWorkloadAutoscalers(t, w, r, mode)
	case "/apis/policy/v1/namespaces/allowed/poddisruptionbudgets":
		writeSiteWorkloadDisruptions(t, w, mode)
	default:
		t.Error("工作负载策略盘点访问了未授权命名空间或资源")
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeSiteWorkloadAutoscalers(t *testing.T, w http.ResponseWriter, r *http.Request, mode string) {
	t.Helper()
	version, next := "90", "autoscale+page"
	namespace, name := "allowed", "api-scale"
	spec := map[string]any{
		"scaleTargetRef": map[string]string{"kind": "Deployment", "name": "api", "apiVersion": "apps/v1"},
		"maxReplicas":    10,
		"metrics":        []any{map[string]any{"external": map[string]any{"metric": workloadPolicyPrivate}}},
	}
	status := map[string]any{"observedGeneration": 2, "currentReplicas": 2, "desiredReplicas": 3}
	cursor := r.URL.Query().Get("continue")
	switch cursor {
	case "":
	case "autoscale+page":
		name, next = "custom-scale", ""
		spec["scaleTargetRef"] = map[string]string{"kind": "Worker", "name": "batch", "apiVersion": "workers.example/v1beta1"}
		spec["minReplicas"] = 0
		status = map[string]any{"currentReplicas": 0, "desiredReplicas": 0}
		switch mode {
		case "pagination-drift":
			version = "91"
		case "outside-namespace":
			namespace = "outside"
		}
	default:
		t.Error("HPA 分页游标未按原值传递")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	metadata := workloadPolicyMetadata(name, namespace)
	if cursor != "" {
		delete(metadata, "generation")
	}
	writeWorkloadFixture(t, w, map[string]any{
		"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscalerList",
		"metadata": map[string]string{"resourceVersion": version, "continue": next},
		"items":    []any{map[string]any{"metadata": metadata, "spec": spec, "status": status}},
	})
}

func writeSiteWorkloadDisruptions(t *testing.T, w http.ResponseWriter, mode string) {
	t.Helper()
	if mode == "budget-forbidden" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	allowed, threshold := 0, "50%"
	switch mode {
	case "invalid-threshold":
		threshold = "101%"
	case "updated":
		allowed = 1
	}
	writeWorkloadFixture(t, w, map[string]any{
		"apiVersion": "policy/v1", "kind": "PodDisruptionBudgetList", "metadata": map[string]string{"resourceVersion": "92"},
		"items": []any{
			map[string]any{
				"metadata": workloadPolicyMetadata("budget-none", "allowed"),
				"spec":     map[string]any{"selector": nil, "minAvailable": 0},
			},
			map[string]any{
				"metadata": workloadPolicyMetadata("budget-filtered", "allowed"),
				"spec": map[string]any{
					"selector":     map[string]any{"matchLabels": map[string]string{"app": workloadPolicyPrivate}},
					"minAvailable": 1, "unhealthyPodEvictionPolicy": "AlwaysAllow",
				},
				"status": map[string]any{"observedGeneration": 1, "disruptionsAllowed": 3, "currentHealthy": 4, "desiredHealthy": 1, "expectedPods": 5},
			},
			map[string]any{
				"metadata": workloadPolicyMetadata("budget-all", "allowed"),
				"spec":     map[string]any{"selector": map[string]any{}, "maxUnavailable": threshold},
				"status": map[string]any{
					"observedGeneration": 2, "disruptionsAllowed": allowed, "currentHealthy": 2 + allowed, "desiredHealthy": 2, "expectedPods": 4,
					"disruptedPods": map[string]string{workloadPolicyPrivate: "2026-01-01T00:00:00Z"},
				},
			},
		},
	})
}

func workloadPolicyMetadata(name, namespace string) map[string]any {
	return map[string]any{"name": name, "uid": name + "-uid", "namespace": namespace, "resourceVersion": "88",
		"generation": 2, "annotations": map[string]string{"example.test/private": workloadPolicyPrivate}}
}
