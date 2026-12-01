package kubernetes

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func autoscalerFixture(name, namespace, kind, target, version string) autoscalerObject {
	item := autoscalerObject{Metadata: objectMeta{Name: name, Namespace: namespace, UID: "uid-" + name}}
	item.Spec.Target = autoscalerTarget{typeMeta: typeMeta{Version: version, Kind: kind}, Name: target}
	return item
}

func makeAutoscalerPage(version, cursor string, items ...autoscalerObject) autoscalerPage {
	if items == nil {
		items = []autoscalerObject{}
	}
	return autoscalerPage{typeMeta: typeMeta{Version: autoscalerVersion, Kind: autoscalerKind + "List"},
		Metadata: listMetadata{ResourceVersion: version, Continue: cursor}, Items: items}
}

func TestManualScaleAutoscalerPreflight(t *testing.T) {
	t.Parallel()
	deployment := provider.WorkloadScaleTarget{UID: "deployment-a", Namespace: "work", Kind: "Deployment", Name: "app"}
	stateful := provider.WorkloadScaleTarget{UID: "stateful-a", Namespace: "work", Kind: "StatefulSet", Name: "app"}
	unrelated := autoscalerFixture("hpa-other", "work", "Deployment", "other", "apps/v1")
	matched := autoscalerFixture("hpa-app", "work", "Deployment", "app", "apps/v1")
	first := makeAutoscalerPage("9", "token-next", unrelated)
	for _, tc := range []struct {
		name   string
		target provider.WorkloadScaleTarget
		first  autoscalerPage
		second autoscalerPage
		status int
		want   provider.FailureKind
	}{
		{"second page matches", deployment, first, makeAutoscalerPage("9", "", matched), 0, provider.WorkloadManagedByHPA},
		{"different kind not selected", stateful, makeAutoscalerPage("9", "", matched), autoscalerPage{}, 0, ""},
		{"statefulset target version inferred", stateful, makeAutoscalerPage("9", "", autoscalerFixture("hpa-app", "work", "StatefulSet", "app", "")), autoscalerPage{}, 0, provider.WorkloadManagedByHPA},
		{"legacy deployment group", deployment, makeAutoscalerPage("9", "", autoscalerFixture("hpa-app", "work", "Deployment", "app", "extensions/v1beta1")), autoscalerPage{}, 0, provider.WorkloadManagedByHPA},
		{"same name custom resource", deployment, makeAutoscalerPage("9", "", autoscalerFixture("hpa-app", "work", "Deployment", "app", "example.com/v1")), autoscalerPage{}, 0, ""},
		{"version changed", deployment, first, makeAutoscalerPage("10", "", matched), 0, provider.InvalidResponse},
		{"looping cursor", deployment, first, makeAutoscalerPage("9", "token-next"), 0, provider.InvalidResponse},
		{"duplicate autoscaler", deployment, first, makeAutoscalerPage("9", "", unrelated), 0, provider.InvalidResponse},
		{"namespace mismatch", deployment, makeAutoscalerPage("9", "", autoscalerFixture("hpa-app", "foreign", "Deployment", "app", "apps/v1")), autoscalerPage{}, 0, provider.InvalidResponse},
		{"missing list authority", deployment, autoscalerPage{}, autoscalerPage{}, http.StatusForbidden, provider.Unauthorized},
		{"missing list endpoint", deployment, autoscalerPage{}, autoscalerPage{}, http.StatusNotFound, provider.InvalidResponse},
		{"expired list cursor", deployment, autoscalerPage{}, autoscalerPage{}, http.StatusGone, provider.ExpiredCursor},
		{"throttled list", deployment, autoscalerPage{}, autoscalerPage{}, http.StatusTooManyRequests, provider.Throttled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pages atomic.Int32
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/apis/autoscaling/v1/namespaces/work/horizontalpodautoscalers" || query.Get("limit") != "100" {
					t.Error("unexpected autoscaler request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				page := tc.first
				switch pages.Add(1) {
				case 1:
					if query.Has("continue") {
						t.Error("first autoscaler page had a cursor")
					}
				case 2:
					if query.Get("continue") != tc.first.Metadata.Continue {
						t.Error("autoscaler cursor was not propagated")
					}
					page = tc.second
				default:
					t.Error("autoscaler preflight read an extra page")
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(page); err != nil {
					t.Error(err)
				}
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			err = client.requireManualScale(t.Context(), tc.target)
			if (tc.want == "" && err != nil) || (tc.want != "" && !provider.IsFailure(err, tc.want)) {
				t.Fatalf("preflight returned %v, want %q", err, tc.want)
			}
		})
	}
}
