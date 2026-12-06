package kubernetes

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestReadIngressClassObservation(t *testing.T) {
	for _, tc := range []struct {
		name, spec, scope string
		want              provider.FailureKind
	}{
		{name: "resolved-without-parameters"},
		{name: "default-cluster-scope", spec: `,"parameters":{"kind":"Example","name":"config"}`, scope: "Cluster"},
		{name: "namespace-scoped", spec: `,"parameters":{"scope":"Namespace","namespace":"parameters"}`, scope: "Namespace"},
		{name: "malformed-scope", spec: `,"parameters":{"scope":""}`, want: provider.InvalidResponse},
		{name: "missing-namespace", spec: `,"parameters":{"scope":"Namespace"}`, want: provider.InvalidResponse},
		{name: "namespace-on-cluster-reference", spec: `,"parameters":{"namespace":"parameters"}`, want: provider.InvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/apis/networking.k8s.io/v1/ingressclasses/traefik" || r.URL.RawQuery != "" {
					t.Error("unexpected IngressClass request")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"apiVersion":"networking.k8s.io/v1","kind":"IngressClass",
					"metadata":{"name":"traefik","uid":"traefik-uid","resourceVersion":"40",
					"annotations":{"ingressclass.kubernetes.io/is-default-class":"TRUE"}},
					"spec":{"controller":"traefik.io/ingress-controller"%s}}`, tc.spec)
			}))
			t.Cleanup(server.Close)
			site := &Site{Client: &Client{client: server.Client(), endpoint: server.URL}}
			observation, err := site.readIngressClass(t.Context(), newObservationBudget(), "traefik")
			if tc.want != "" {
				if !provider.IsFailure(err, tc.want) || observation != nil {
					t.Fatalf("invalid class returned %+v, %v", observation, err)
				}
				return
			}
			if err != nil || observation == nil || observation.State != provider.IngressClassResolved || observation.Default == nil || *observation.Default || observation.ParametersScope != tc.scope {
				t.Fatalf("unexpected class observation: %+v, %v", observation, err)
			}
		})
	}
}

func TestIngressClassObservationPreservesThrottle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "11")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	site := &Site{Client: &Client{client: server.Client(), endpoint: server.URL}}
	observation, err := site.readIngressClass(t.Context(), newObservationBudget(), "traefik")
	var failure *provider.Failure
	if observation != nil || !errors.As(err, &failure) || failure.Kind != provider.Throttled || failure.RetryAfter != 11*time.Second {
		t.Fatalf("throttle was lost: %+v, %v", observation, err)
	}
}
