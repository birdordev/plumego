package podmonitor

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/internal/identity"
)

func TestHistoryUsesOnlyBoundSelectorsAndBoundedWindows(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" || r.Header.Get("Authorization") != "Bearer history-fixture" {
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(403)
			return
		}
		q := r.URL.Query()
		if q.Get("query") != `sum(cmp:pod_receive_bytes_per_second{cluster="verified-source",namespace="work",pod_uid="pod-uid",network_scope="pod"})` ||
			q.Get("step") != "15" || q.Get("limit") != "2" || q.Get("timeout") != "2s" {
			t.Errorf("unbounded query %s", r.URL.RawQuery)
			w.WriteHeader(400)
			return
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"values":[[%s,"2048"],[%s,"4096"]]}]}}`,
			q.Get("start"), q.Get("end"))
	}))
	defer server.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	config := HistoryConfig{Endpoint: server.URL, CA: string(cert), Bearer: "history-fixture", Networks: []string{"127.0.0.1/32"},
		Bindings: []HistoryBinding{{Tenant: "allowed", Project: "project", Cluster: "anchor", Namespace: "work", SourceCluster: "verified-source"}}}
	h, err := NewHistory(config)
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseIdleConnections()
	key := Key{Cluster: "anchor", Namespace: "work"}
	if h.source(identity.Scope{Tenant: "other", Project: "project"}, key) != "" {
		t.Fatal("foreign tenant obtained the history binding")
	}
	source := h.source(identity.Scope{Tenant: "allowed", Project: "project"}, key)
	series, err := h.read(t.Context(), "allowed", source, "work", "pod-uid", "receive", 900)
	if err != nil || len(series.Points) != 2 || *series.Points[1].Value != 4096 {
		t.Fatalf("wrong series: %+v %v", series, err)
	}
	var acquired int
	for i := 0; i < 4; i++ {
		if h.acquire("allowed") {
			acquired++
		}
	}
	if acquired != 3 || !h.acquire("other") {
		t.Fatal("tenant budget did not isolate capacity")
	}
	h.release("other")
	for range acquired {
		h.release("allowed")
	}
	binding := config.Bindings[0]
	binding.Tenant = "other"
	config.Bindings = append(config.Bindings, binding)
	if _, err := NewHistory(config); err == nil {
		t.Fatal("same physical data was assigned to two scopes")
	}
	config.Endpoint = strings.Replace(config.Endpoint, "https:", "http:", 1)
	if _, err := NewHistory(config); err == nil {
		t.Fatal("cleartext endpoint accepted")
	}
}
