package kubernetes

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestNodeMetricsVersionFallbackAndUnits(t *testing.T) {
	for _, usage := range []string{`{"cpu":"487558164n","memory":"732212Ki"}`, `{"cpu":"illegal","memory":"1Gi"}`} {
		t.Run(usage, func(t *testing.T) {
			source := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/namespaces/anchor":
					_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"anchor","uid":"anchor-fixture-uid"}}`)
				case "/apis/metrics.k8s.io/v1/nodes":
					w.WriteHeader(http.StatusNotFound)
				case "/apis/metrics.k8s.io/v1beta1/nodes":
					_, _ = fmt.Fprintf(w, `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"NodeMetricsList","items":[{"metadata":{"name":"node-1"},"timestamp":"2026-12-09T05:00:00Z","window":"30s","usage":%s}]}`, usage)
				default:
					t.Errorf("unexpected Kubernetes request %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			site, err := NewSite(source, "metrics", "")
			if err != nil {
				t.Fatal(err)
			}
			defer site.CloseIdleConnections()
			items, err := site.ReadNodeMetrics(t.Context())
			if strings.Contains(usage, "illegal") {
				if err == nil {
					t.Fatal("invalid units yielded utilization")
				}
				return
			}
			if err != nil || len(items) != 1 || items[0].CPUMilli != 488 ||
				items[0].MemoryBytes != 732212*1024 || items[0].Window != 30*time.Second {
				t.Fatalf("unexpected metrics: %+v, %v", items, err)
			}
		})
	}
}
