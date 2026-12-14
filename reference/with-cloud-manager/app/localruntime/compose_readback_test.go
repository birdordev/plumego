package localruntime

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestComposeFailureRequiresExactDeploymentReadback(t *testing.T) {
	plan := ComposePlan{Project: "site", ConfigSHA256: strings.Repeat("b", 64), Services: []string{"web"}}
	for _, test := range []struct {
		name, listedState, inspectedState, health, operation string
		running, missing, want                               bool
	}{
		{name: "materialized but never started", listedState: "created", inspectedState: "configured", operation: "release", want: true},
		{name: "exited", listedState: "exited", inspectedState: "exited", operation: "release", want: true},
		{name: "unhealthy", listedState: "running", inspectedState: "running", health: "unhealthy", operation: "release", running: true, want: true},
		{name: "still starting", listedState: "running", inspectedState: "running", health: "starting", operation: "release", running: true},
		{name: "state changed", listedState: "created", inspectedState: "running", operation: "release", running: true},
		{name: "older operation", listedState: "created", inspectedState: "created", operation: "previous"},
		{name: "no installed candidate", missing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			id := strings.Repeat("a", 64)
			labels := map[string]string{projectLabel: plan.Project, serviceLabel: "web", composeVersionLabel: plan.ConfigSHA256,
				composeOperationLabel: test.operation}
			containers := make([]composeContainer, 0, 1)
			if !test.missing {
				containers = append(containers, composeContainer{ID: id, State: test.listedState, Labels: labels})
			}
			var inspection composeContainerInspection
			inspection.ID, inspection.Config.Labels = id, labels
			inspection.State.Status, inspection.State.Running = test.inspectedState, test.running
			if test.health != "" {
				inspection.State.Health = &struct{ Status string }{Status: test.health}
			}
			client := &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
				var value any
				switch req.URL.Path {
				case "/containers/json":
					value = containers
				case "/containers/" + id + "/json":
					value = inspection
				default:
					t.Errorf("unexpected engine request: %s", req.URL.Path)
					return nil, errObservation
				}
				body, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}
			failed, err := observeFailedComposeDeployment(t.Context(), client, plan, "release")
			if failed != test.want || err != nil {
				t.Fatalf("deployment failure = %t, %v; want %t", failed, err, test.want)
			}
		})
	}
}
