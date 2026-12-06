package cloudtest

import (
	"net/http"
	"sync/atomic"
	"testing"
)

type siteIngressFixture struct {
	mode       atomic.Pointer[string]
	classReads atomic.Int32
}

func (f *siteIngressFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+ingressBearer {
		fixture := siteNodeFixture{}
		fixture.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("入口盘点发出了非只读请求")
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
	case "/apis/networking.k8s.io/v1/namespaces/allowed/ingresses":
		writeIngressFixturePage(t, w, r, mode)
	case "/apis/networking.k8s.io/v1/ingressclasses/traefik":
		f.classReads.Add(1)
		writeIngressClassFixture(t, w, mode)
	case "/api/v1/namespaces/allowed/services":
		writeIngressServicesFixture(t, w)
	case "/apis/discovery.k8s.io/v1/namespaces/allowed/endpointslices":
		writeIngressEndpointsFixture(t, w, mode)
	default:
		t.Error("入口盘点访问了未授权资源或命名空间")
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeIngressClassFixture(t *testing.T, w http.ResponseWriter, mode string) {
	t.Helper()
	name := "traefik"
	switch mode {
	case "class-forbidden":
		w.WriteHeader(http.StatusForbidden)
		return
	case "class-absent":
		w.WriteHeader(http.StatusNotFound)
		return
	case "class-wrong-name":
		name = "another-class"
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "IngressClass",
		"metadata": map[string]any{"name": name, "uid": "class-uid", "resourceVersion": "84", "annotations": map[string]string{
			"ingressclass.kubernetes.io/is-default-class": "true", "private-annotation": "undisclosed",
		}},
		"spec": map[string]any{"controller": "traefik.io/ingress-controller", "parameters": map[string]string{
			"scope": "Namespace", "namespace": "private-parameters-namespace", "name": "private-class-config", "kind": "ConfigMap",
		}},
	})
}

func writeIngressFixturePage(t *testing.T, w http.ResponseWriter, r *http.Request, mode string) {
	t.Helper()
	version, next := "80", "ingress+next"
	item := ingressFixtureDocument()
	switch r.URL.Query().Get("continue") {
	case "":
	case "ingress+next":
		next = ""
		if mode == "ingress-page-drift" {
			version = "81"
		}
		ns := "allowed"
		if mode == "ingress-other-namespace" {
			ns = "outside"
		}
		item = map[string]any{"metadata": map[string]string{"name": "placeholder", "uid": "placeholder-uid",
			"namespace": ns, "resourceVersion": version}, "spec": map[string]any{"ingressClassName": "traefik",
			"rules": []any{map[string]string{"host": "placeholder.example.test"}}}}
	default:
		t.Error("Ingress 分页没有保留原始游标")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "IngressList",
		"metadata": map[string]string{"resourceVersion": version, "continue": next}, "items": []any{item}})
}

func ingressFixtureDocument() map[string]any {
	serviceBackend := func(name string, port map[string]any) map[string]any {
		return map[string]any{"service": map[string]any{"name": name, "port": port}}
	}
	httpPath := func(path string, backend map[string]any) map[string]any {
		return map[string]any{"path": path, "pathType": "Prefix", "backend": backend}
	}
	paths := []any{
		httpPath("/admin", serviceBackend("web", map[string]any{"number": 8443})),
		httpPath("/missing", serviceBackend("missing", map[string]any{"number": 80})),
		httpPath("/bad-port", serviceBackend("web", map[string]any{"number": 4444})),
		httpPath("/dns", serviceBackend("dns-alias", map[string]any{"number": 443})),
		httpPath("/resource", map[string]any{"resource": map[string]string{"apiGroup": "example.test", "kind": "StorageBucket", "name": "static"}}),
	}
	return map[string]any{
		"metadata": map[string]any{"name": "web-routes", "uid": "web-routes-uid", "namespace": "allowed", "resourceVersion": "80",
			"annotations": map[string]string{"annotation": "private-annotation"}},
		"spec": map[string]any{"ingressClassName": "traefik", "defaultBackend": serviceBackend("web", map[string]any{"name": "http"}),
			"tls":   []any{map[string]any{"hosts": []string{"apps.example.test"}, "secretName": "private-tls-key"}},
			"rules": []any{map[string]any{"host": "apps.example.test", "http": map[string]any{"paths": paths}}}},
		"status": map[string]any{"loadBalancer": map[string]any{"ingress": []any{map[string]string{"ip": "192.0.2.57"}}}},
	}
}

func writeIngressServicesFixture(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	items := []any{
		map[string]any{"metadata": map[string]string{"namespace": "allowed", "name": "web", "uid": "web-uid", "resourceVersion": "43"},
			"spec": map[string]any{"type": "ClusterIP", "clusterIP": "10.42.0.15", "ports": []any{
				map[string]any{"name": "http", "port": 80}, map[string]any{"name": "admin", "port": 8443},
			}}},
		map[string]any{"metadata": map[string]string{"namespace": "allowed", "name": "dns-alias", "uid": "alias-uid", "resourceVersion": "43"},
			"spec": map[string]any{"type": "ExternalName", "externalName": "private.example.test"}},
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "ServiceList",
		"metadata": map[string]string{"resourceVersion": "44"}, "items": items})
}

func writeIngressEndpointsFixture(t *testing.T, w http.ResponseWriter, mode string) {
	t.Helper()
	if mode == "endpoint-forbidden" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	makeSlice := func(name, owner, port, address string, ready bool) map[string]any {
		slice := siteEndpointSlice(name, "allowed", owner, []any{siteEndpoint(address, ready, false)})
		slice["ports"] = []any{map[string]any{"name": port, "port": 8080, "protocol": "TCP"}}
		return slice
	}
	items := []any{
		makeSlice("web-http", "web-uid", "http", "10.42.0.1", true),
		makeSlice("web-admin", "web-uid", "admin", "10.42.0.2", mode == "healthy-admin"),
		makeSlice("web-old", "old-web-uid", "admin", "10.42.0.9", true),
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSliceList",
		"metadata": map[string]string{"resourceVersion": "70"}, "items": items})
}
