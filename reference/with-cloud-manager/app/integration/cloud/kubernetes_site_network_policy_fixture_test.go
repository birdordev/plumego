package cloudtest

import (
	"net/http"
	"sync/atomic"
	"testing"
)

const networkPolicyBearer = "fixture-k8s-network-policy-reader"
const networkPolicyPrivate = "fixture-network-selector-private"

type networkPolicyFixture struct{ mode atomic.Pointer[string] }

func (f *networkPolicyFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+networkPolicyBearer {
		nodes := siteNodeFixture{}
		nodes.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("网络策略采集发出了非只读请求")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/v1/namespaces/anchor" {
		writeWorkloadFixture(t, w, map[string]any{
			"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]string{"uid": "anchor-uid", "name": "anchor"},
		})
		return
	}
	if r.URL.Path != "/apis/networking.k8s.io/v1/namespaces/allowed/networkpolicies" || r.URL.Query().Get("limit") == "" {
		t.Error("网络策略采集越过了白名单或没有分页上限")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	mode := ""
	if current := f.mode.Load(); current != nil {
		mode = *current
	}
	if mode == "forbidden" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	name, uid, namespace, version, next := "a-default-isolation", "network-policy-a", "allowed", "90", "cursor+page"
	spec := map[string]any{"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"}}
	switch r.URL.Query().Get("continue") {
	case "":
	case "cursor+page":
		name, uid, next = "z-selective-ingress", "network-policy-z", ""
		portRange := 8045
		if mode == "outside" {
			namespace = "foreign"
		}
		if mode == "revision-drift" {
			version = "91"
		}
		if mode == "duplicate" {
			uid = "network-policy-a"
		}
		if mode == "invalid-port" {
			portRange = 100
		}
		spec = map[string]any{
			"podSelector": map[string]any{"matchLabels": map[string]string{"app": networkPolicyPrivate}},
			"ingress": []any{map[string]any{
				"ports": []any{map[string]any{"port": 8040, "endPort": portRange}, map[string]any{"protocol": "UDP", "port": "metrics"}, map[string]any{"protocol": "SCTP"}},
				"from": []any{
					map[string]any{"namespaceSelector": map[string]any{}, "podSelector": map[string]any{"matchLabels": map[string]string{"app": networkPolicyPrivate}}},
					map[string]any{"ipBlock": map[string]any{"cidr": "2001:db8:90::/48", "except": []string{"2001:db8:90:2::/64"}}},
				},
			}},
		}
		if mode == "updated" {
			spec["egress"] = []any{map[string]any{}}
		}
	default:
		t.Error("网络策略采集未原样传递分页令牌")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicyList", "metadata": map[string]string{"resourceVersion": version, "continue": next},
		"items": []any{map[string]any{"metadata": map[string]string{"name": name, "namespace": namespace, "uid": uid, "resourceVersion": "89"}, "spec": spec}},
	})
}
