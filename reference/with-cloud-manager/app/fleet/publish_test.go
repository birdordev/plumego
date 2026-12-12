package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/localruntime"
)

func TestFleetObservationTimelineDoesNotJoinReplacedNode(t *testing.T) {
	s := Station{Plan: testPlan()}
	now := time.Now().UTC()
	o := FleetObservation{At: now, APIReady: true, Nodes: make([]NodeObservation, len(s.Plan.Nodes))}
	for i := range o.Nodes {
		o.Nodes[i] = NodeObservation{UID: "old-node", Condition: "ready", Reachable: true, Service: "active"}
	}
	first := s.observationResources(o, nil, nil)
	if first[0].Fleet.PlanSHA256 != s.Plan.digest() || first[1].Fleet.PlanSHA256 != "" || first[0].ID != s.Plan.ObservationResourceID() {
		t.Fatal("fleet observation did not bind the root to the fleet plan")
	}
	prior, err := s.fleetPrevious(localruntime.Snapshot{Resources: first})
	if err != nil {
		t.Fatal(err)
	}
	o.At = now.Add(time.Minute)
	o.Nodes[0].UID = "new-node"
	o.Nodes[0].Condition = "not_ready"
	o.Nodes[1].Condition = "not_ready"
	next := s.observationResources(o, prior, nil)
	for _, event := range next[1].Fleet.Timeline {
		if !event.At.Equal(o.At) {
			t.Fatal("event from old node was carried to replacement")
		}
	}
	if len(next[2].Fleet.Timeline) != len(first[2].Fleet.Timeline)+1 {
		t.Fatal("matching node lost its state history")
	}
}

func TestFleetPublishReportsRedfishFailureAndSavesDegradedSnapshot(t *testing.T) {
	const collection = "/v1/tenants/tenant/projects/project/local-connectors/fleet-fixture"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		metadata := localruntime.Connector{Registration: localruntime.Registration{ID: "fleet-fixture", Agent: "agent"}, Sequence: 2}
		var body any = metadata
		switch {
		case r.Method == http.MethodGet && r.URL.Path == collection:
			body = localruntime.Snapshot{Connector: metadata}
		case r.Method == http.MethodGet && r.URL.Path == collection+"/observation":
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tenants/tenant/projects/project/assets":
			w.WriteHeader(http.StatusForbidden)
			return
		case r.Method == http.MethodPut && r.URL.Path == collection+"/observation":
			var report localruntime.Report
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				t.Errorf("decode fleet report: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if report.Resources == nil || len(*report.Resources) != 21 || (*report.Resources)[1].Fleet.Hardware != "unknown" {
				t.Error("expected a degraded snapshot with unknown hardware")
			}
			metadata.Sequence = report.Sequence
			body = metadata
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": body}); err != nil {
			t.Errorf("write fleet fixture response: %v", err)
		}
	}))
	defer server.Close()

	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("fixture-only"), 0600); err != nil {
		t.Fatal(err)
	}
	station := Station{Plan: testPlan(), Remote: unavailableFleetRemote{}}
	saved, err := station.PublishObservation(t.Context(), server.URL, token, "fleet-fixture")
	var status *projecthttp.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusForbidden || saved.Sequence != 3 {
		t.Fatalf("expected saved observation and original read failure: %+v, %v", saved, err)
	}
}

type unavailableFleetRemote struct{}

func (unavailableFleetRemote) Run(context.Context, Node, string, []string, io.Reader) ([]byte, error) {
	return nil, errors.New("fixture remote unavailable")
}
