package kubernetes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"

	"with-cloud-manager/internal/provider"
)

const monitorPodFixture = `{"metadata":{"uid":"old-pod","name":"web","namespace":"work","resourceVersion":"41",
	"creationTimestamp":"2026-12-09T06:00:00Z","ownerReferences":[{"uid":"rs-one","name":"web-rs","kind":"ReplicaSet","controller":true}]},
	"spec":{"nodeName":"worker","containers":[{"name":"nginx","resources":{"requests":{"cpu":"250m","memory":"128Mi"}}}]},
	"status":{"phase":"Running","conditions":[{"type":"Ready","status":"False"}],
	"containerStatuses":[{"name":"nginx","ready":false,"restartCount":2,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
	"lastState":{"terminated":{"reason":"OOMKilled"}}}]}}`

func TestPodMonitorBaselineWatchAndExpiry(t *testing.T) {
	cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/anchor":
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"anchor","uid":"anchor-fixture-uid"}}`)
		case "/api/v1/namespaces/work/pods":
			if r.URL.Query().Get("watch") == "true" {
				if r.URL.Query().Get("resourceVersion") == "expired" {
					w.WriteHeader(http.StatusGone)
					return
				}
				_, _ = fmt.Fprintf(w, `{"type":"DELETED","object":%s}`, monitorPodFixture)
				return
			}
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"40"},"items":[%s]}`, monitorPodFixture)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	base, err := client.ReadPodBaseline(t.Context(), "work")
	if err != nil || len(base.Items) != 1 || base.Items[0].State() != "unhealthy" || *base.Items[0].Containers[0].CPURequest != 250 ||
		base.Items[0].Containers[0].LastExit != "OOMKilled" {
		t.Fatalf("invalid projected pod: %+v %v", base, err)
	}
	updates, err := client.WatchPodBatch(t.Context(), "work", base.Version)
	if err != nil || len(updates) != 1 || !updates[0].Deleted || updates[0].Version != "41" {
		t.Fatalf("invalid delta: %+v %v", updates, err)
	}
	if _, err := client.WatchPodBatch(t.Context(), "work", "expired"); !provider.IsFailure(err, provider.ExpiredCursor) {
		t.Fatalf("expected expired cursor: %v", err)
	}
	if _, err := client.ReadPodBaseline(t.Context(), "foreign"); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("expected namespace rejection: %v", err)
	}
}

func TestLivePodMonitorBaseline(t *testing.T) {
	path := os.Getenv("CMP_POD_MONITOR_NATIVE_PROFILE")
	if path == "" {
		t.Skip("requires the isolated namespace reader profile")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	base, err := client.ReadPodBaseline(t.Context(), "cmp-pods")
	if err != nil || len(base.Items) != 1 || base.Items[0].Name != "fixture" || base.Items[0].UID == "" {
		t.Fatalf("unexpected real pod baseline: %+v %v", base, err)
	}
}
