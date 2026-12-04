package cloudtest

import (
	"net/http"
	"sync/atomic"
	"testing"
)

const namespacePoliciesBearer = "fixture-namespace-policy-reader"

type namespacePoliciesFixture struct {
	mode atomic.Pointer[string]
}

func (f *namespacePoliciesFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+namespacePoliciesBearer {
		fixture := siteNodeFixture{}
		fixture.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("命名空间策略盘点发出了非只读请求")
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
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]string{"uid": "anchor-uid", "name": "anchor"}})
	case "/api/v1/namespaces/allowed/resourcequotas":
		writeNamespaceQuotaPage(t, w, r, mode)
	case "/api/v1/namespaces/allowed/limitranges":
		if mode == "limit-forbidden" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeWorkloadFixture(t, w, map[string]any{
			"apiVersion": "v1", "kind": "LimitRangeList", "metadata": map[string]string{"resourceVersion": "82"},
			"items": []any{map[string]any{
				"metadata": namespacePolicyMetadata("container-defaults", "allowed"),
				"spec": map[string]any{"limits": []any{map[string]any{
					"type": "Container", "min": map[string]string{"cpu": "100m"}, "max": map[string]string{"cpu": "2"},
					"default": map[string]string{"cpu": "1"}, "defaultRequest": map[string]string{"cpu": "250m"},
					"maxLimitRequestRatio": map[string]string{"cpu": "4"},
				}}},
			}},
		})
	default:
		t.Error("命名空间策略盘点访问了未授权资源或命名空间")
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeNamespaceQuotaPage(t *testing.T, w http.ResponseWriter, r *http.Request, mode string) {
	t.Helper()
	version, next := "80", "quota+next"
	var item map[string]any
	switch r.URL.Query().Get("continue") {
	case "":
		item = namespaceQuotaBudget(mode)
	case "quota+next":
		next = ""
		namespace := "allowed"
		if mode == "quota-page-drift" {
			version = "81"
		}
		if mode == "other-namespace" {
			namespace = "outside"
		}
		item = map[string]any{"metadata": namespacePolicyMetadata("pending", namespace),
			"spec": map[string]any{"hard": map[string]string{"pods": "1"}}}
	default:
		t.Error("配额列表的原始分页游标没有保留")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "ResourceQuotaList",
		"metadata": map[string]string{"resourceVersion": version, "continue": next}, "items": []any{item}})
}

func namespacePolicyMetadata(name, namespace string) map[string]any {
	return map[string]any{"name": name, "uid": name + "-uid", "namespace": namespace,
		"resourceVersion": "79", "annotations": map[string]string{"test.example/sensitive": "private-namespace-policy"}}
}

func namespaceQuotaBudget(mode string) map[string]any {
	cpu := "1500m"
	switch mode {
	case "updated":
		cpu = "500m"
	case "invalid-quantity":
		cpu = "1e129"
	}
	return map[string]any{
		"metadata": namespacePolicyMetadata("budget", "allowed"),
		"spec": map[string]any{
			"hard":   map[string]string{"requests.cpu": "1.5", "requests.memory": "1Gi", "pods": "12", "count/services": "7"},
			"scopes": []string{"NotTerminating"},
			"scopeSelector": map[string]any{"matchExpressions": []any{map[string]any{
				"scopeName": "PriorityClass", "operator": "In", "values": []string{"interactive"},
			}}},
		},
		"status": map[string]any{
			"hard": map[string]string{"requests.cpu": "1500m", "requests.memory": "1024Mi", "pods": "10", "count/services": "7"},
			"used": map[string]string{"requests.cpu": cpu, "requests.memory": "1025Mi", "pods": "8"},
		},
	}
}
