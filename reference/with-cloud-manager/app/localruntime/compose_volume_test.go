package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveComposeVolumeCleanup(t *testing.T) {
	path := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROFILE")
	target := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROJECT")
	if path == "" || target == "" {
		t.Skip("requires an isolated Compose volume fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	raw, err := privateFile(path, 4096)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := decodeComposeProfile(raw, target)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CMP_TEST_MANAGED_COMPOSE_REQUIRE_ROOTLESS") == "1" {
		checkLiveRootlessPodman(t, ctx, profile)
	}
	preview := func() (OperationPlan, error) {
		var out strings.Builder
		err := RunCompose(ctx, []string{"plan-volume", path, target, "state"}, &out)
		if err != nil {
			return OperationPlan{}, err
		}
		var plan OperationPlan
		if json.Unmarshal([]byte(out.String()), &plan) != nil || !plan.valid() {
			t.Fatalf("invalid volume cleanup plan: %s", out.String())
		}
		return plan, nil
	}
	plan, err := preview()
	if os.Getenv("CMP_TEST_COMPOSE_VOLUME_ATTACHED") == "1" {
		if !errors.Is(err, errComposePlan) {
			t.Fatalf("attached or stopped container still has its volume, plan should be denied: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{ComposeProfiles: []string{path}, Docker: &dockerSource{
		Socket: profile.Socket, EngineID: profile.EngineID, Projects: []string{target},
	}}
	if profile.Runtime == "podman" {
		cfg.Docker = nil
		cfg.PodmanCompose = []podmanComposeSource{{Socket: profile.Socket, EngineID: profile.EngineID, Projects: []string{target}}}
	}
	op := Operation{OperationInput: OperationInput{ID: "remove-state", Plan: plan}}
	for _, authorize := range []operationGate{nil, func(context.Context) error { return ErrConflict }} {
		if state, wrote, err := removeComposeVolumeOperation(ctx, cfg, op, true, authorize); state != "" || wrote ||
			!errors.Is(err, ErrConflict) || operationFailurePhases(err) != "authorization" {
			t.Fatalf("missing or withdrawn approval permitted destructive dispatch: %q %t %v", state, wrote, err)
		}
	}
	alreadySafe, err := preview()
	if err != nil || alreadySafe != plan {
		t.Fatal("refused removal changed the volume")
	}
	if state, wrote, err := removeComposeVolumeOperation(ctx, cfg, op, true, func(context.Context) error { return nil }); state != "absent" || !wrote || err != nil {
		t.Fatalf("approved cleanup failed: %q %t %v", state, wrote, err)
	}
	if state, wrote, err := removeComposeVolumeOperation(ctx, cfg, op, false, nil); state != "absent" || wrote || err != nil {
		t.Fatalf("volume receipt did not reconcile without another write: %q %t %v", state, wrote, err)
	}
}

func TestPodmanComposeVolumeFingerprintBindsNativeCreationTime(t *testing.T) {
	ctx := t.Context()
	profile := ComposeProfile{Runtime: "podman", Project: "site", Version: "v1", EngineID: strings.Repeat("a", 64)}
	inspect := func(creation string) string {
		t.Helper()
		client := &http.Client{Transport: leaseTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/v4.0.0/libpod/volumes/site_state/json" {
				t.Fatalf("unexpected volume endpoint: %s", r.URL)
			}
			return volumeFixtureResponse(http.StatusOK, volumeFixtureJSON(creation)), nil
		})}
		fingerprint, err := profile.inspectVolume(ctx, client, "state", "site_state")
		if err != nil {
			t.Fatal(err)
		}
		return fingerprint
	}
	a := inspect("2026-12-15T00:00:00.001Z")
	b := inspect("2026-12-15T00:00:00.002Z")
	if !validSHA(a) || !validSHA(b) || a == b {
		t.Fatalf("a same-second replacement was indistinguishable: %q %q", a, b)
	}
	target := volumeTarget{name: "site_state", artifact: strings.Repeat("b", 64)}
	podman, err := volumePlan(profile, target, "state", a, nil)
	if err != nil {
		t.Fatal(err)
	}
	profile.Runtime = ""
	docker, err := volumePlan(profile, target, "state", a, nil)
	if err != nil || podman.SHA256 == docker.SHA256 {
		t.Fatalf("approval was reusable across engines: %v", err)
	}
	previousDockerPlan := docker
	previousDockerPlan.SHA256 = ""
	previousDockerWire, err := json.Marshal(struct {
		OperationPlan
		Engine string
		Name   string
	}{previousDockerPlan, digest([]byte(profile.EngineID)), target.name})
	if err != nil || docker.SHA256 != digest(previousDockerWire) {
		t.Fatalf("existing Docker approvals no longer match: %v", err)
	}
}

func TestComposeVolumeReportsLostWriteResponseAndVerifiesAbsence(t *testing.T) {
	const missingResponse = "engine connection lost"
	for _, remaining := range []bool{false, true} {
		deletes := 0
		client := &http.Client{Transport: leaseTestTransport(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.Method == http.MethodDelete && r.URL.Path == "/volumes/site_state" && r.URL.Query().Get("force") == "false":
				deletes++
				return nil, errors.New(missingResponse)
			case r.Method == http.MethodGet && r.URL.Path == "/volumes/site_state":
				if remaining {
					return volumeFixtureResponse(http.StatusOK, volumeFixtureJSON("2026-12-15T00:00:00Z")), nil
				}
				return volumeFixtureResponse(http.StatusNotFound, ""), nil
			case r.Method == http.MethodGet && r.URL.Path == "/info":
				return volumeFixtureResponse(http.StatusOK, `{"ID":"engine"}`), nil
			default:
				t.Fatalf("unexpected engine request: %s %s", r.Method, r.URL)
				return nil, ErrInvalid
			}
		})}
		profile := ComposeProfile{Project: "site", EngineID: "engine"}
		state, err := profile.deleteVolume(t.Context(), client, "state", "site_state")
		wantState, wantPhases := "absent", "engine_write"
		if remaining {
			wantState, wantPhases = "", "engine_write,readback"
		}
		if deletes != 1 || state != wantState || err == nil || operationFailurePhases(err) != wantPhases {
			t.Fatalf("remaining=%t: state=%q deletes=%d err=%v", remaining, state, deletes, err)
		}
	}
}

func volumeFixtureJSON(creation string) string {
	return `{"Name":"site_state","Driver":"local","Scope":"local","CreatedAt":"` + creation +
		`","Labels":{"com.docker.compose.project":"site","com.docker.compose.volume":"state"}}`
}

func volumeFixtureResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}
