package localruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/delivery"
)

func TestComposeVersionProbePlan(t *testing.T) {
	app := delivery.Application{Name: "shop", Version: "v1", Template: "web", Port: 8080, HealthPath: "/version", ReadinessVersion: "v1", Image: "example.test/shop@sha256:" + strings.Repeat("a", 64)}
	target := delivery.ComposeTarget{Runtime: "podman", Binary: "/bin/compose", Socket: "/tmp/engine", EngineID: "engine", Port: 18888}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	bundle, err := delivery.PrepareCompose(app, target, root)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bundle.Profile)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := decodeComposeProfile(data, app.Name)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(profile.File)
	if err != nil {
		t.Fatal(err)
	}
	original, probe, err := resolveComposePlan(profile, "install", raw)
	if err != nil || probe == nil || probe.port != 18888 || probe.path != "/version" || probe.version != "v1" || probe.service != "web" {
		t.Fatalf("probe: %+v %v", probe, err)
	}
	changed, err := describeComposePlan(profile, "install", []byte(strings.ReplaceAll(string(raw), "/version", "/another")))
	if err != nil || changed.PlanSHA256 == original.PlanSHA256 {
		t.Fatal("probe drift not bound", err)
	}
	for from, to := range map[string]string{"127.0.0.1": "0.0.0.0", "v1:/version": "v2:/version", "/version": "/../bad", "18888": "80", "tcp": "udp"} {
		bad := strings.ReplaceAll(string(raw), from, to)
		if _, err := describeComposePlan(profile, "install", []byte(bad)); err == nil {
			t.Errorf("invalid probe accepted: %s", to)
		}
	}
	var duplicate struct {
		Name     string
		Services map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &duplicate); err != nil {
		t.Fatal(err)
	}
	duplicate.Services["another"] = duplicate.Services["web"]
	both, err := json.Marshal(duplicate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := describeComposePlan(profile, "install", both); err == nil {
		t.Fatal("multiple probe services accepted")
	}
}

func TestComposeProbeRejectsRestartDuringHTTPReadback(t *testing.T) {
	var queried atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queried.Store(true)
		if _, err := io.WriteString(w, "v1"); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	probe := composeVersionProbe{service: "web", path: "/version", version: "v1", port: server.Listener.Addr().(*net.TCPAddr).Port}
	container := composeContainer{ID: strings.Repeat("a", 64)}
	var before composeContainerInspection
	before.State.StartedAt = "first"
	before.Config.Labels = map[string]string{delivery.ComposeVersionProbeLabel: "v1:/version"}
	client := &http.Client{Transport: leaseTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/containers/"+container.ID+"/json" {
			return nil, errObservation
		}
		started := "first"
		if queried.Load() {
			started = "restarted"
		}
		body := fmt.Sprintf(`{"Id":"%s","State":{"Running":true,"StartedAt":"%s"},"Config":{"Labels":{"%s":"v1:/version"}},"HostConfig":{"PortBindings":{"8080/tcp":[{"HostIP":"127.0.0.1","HostPort":"%d"}]}}}`, container.ID, started, delivery.ComposeVersionProbeLabel, probe.port)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := probe.verify(t.Context(), client, container, before); !queried.Load() || !errors.Is(err, ErrConflict) {
		t.Fatalf("different container generation confirmed the previous probe: %v", err)
	}
	mismatch := composeMismatch{container.ID, "first"}
	proof := &ComposeDeploymentEvidence{Services: []ComposeInstanceEvidence{{Service: "web", ContainerID: container.ID}}}
	if err := mismatch.verifyEvidence(t.Context(), client, proof); !errors.Is(err, ErrConflict) {
		t.Fatal("restart after failed probe confirmed stale evidence")
	}
	mismatch.started = "restarted"
	if err := mismatch.verifyEvidence(t.Context(), client, proof); err != nil {
		t.Fatal(err)
	}
	proof.Services[0].ContainerID = strings.Repeat("b", 64)
	if err := mismatch.verifyEvidence(t.Context(), client, proof); !errors.Is(err, ErrConflict) {
		t.Fatal("replacement confirmed stale evidence")
	}
}
