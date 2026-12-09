package kubernetes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPodLogProjectionDoesNotReturnNativeText(t *testing.T) {
	const failure = "private-token-that-must-not-leave-the-cluster"
	cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/anchor":
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"anchor","uid":"anchor-fixture-uid"}}`)
		case "/api/v1/namespaces/work/pods/web":
			_, _ = fmt.Fprint(w, monitorPodFixture)
		case "/api/v1/namespaces/work/pods/web/log":
			if r.URL.Query().Get("previous") != "true" || r.URL.Query().Get("container") != "nginx" {
				t.Error("invalid bounded log read")
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprintf(w, `2026-12-09T06:00:00Z {"level":"error","msg":"connection refused %s"}`, failure)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	actual, err := client.ReadPodLog(t.Context(), "work", "web", "old-pod", "nginx", true, 100)
	if err != nil || len(actual) != 1 || actual[0].Code != "connection_refused" || actual[0].Level != "error" {
		t.Fatalf("bad diagnostic projection: %+v %v", actual, err)
	}
	raw, err := json.Marshal(actual)
	if err != nil || strings.Contains(string(raw), failure) {
		t.Fatal("native log material escaped the projection")
	}
	if _, err := client.ReadPodLog(t.Context(), "work", "web", "new-pod", "nginx", true, 100); err == nil {
		t.Fatal("same-name replacement could read the old pod log")
	}
}
