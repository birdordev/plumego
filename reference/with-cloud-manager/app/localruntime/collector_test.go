package localruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadDockerCompose(t *testing.T) {
	t.Parallel()
	var infoCalls atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s", r.Method)
		}
		label := map[string]string{projectLabel: "approved", serviceLabel: "api", "secret": "unpublished"}
		if r.URL.Path != "/info" && !strings.Contains(r.URL.Query().Get("filters"), projectLabel) {
			t.Error("missing project filter")
		}
		var result any
		switch r.URL.Path {
		case "/info":
			infoCalls.Add(1)
			result = map[string]string{"ID": "engine-id"}
		case "/containers/json":
			result = []dockerContainer{
				{ID: strings.Repeat("a", 64), State: "running", Labels: label},
				{ID: strings.Repeat("b", 64), State: "exited", Labels: map[string]string{projectLabel: "private", serviceLabel: "db"}},
			}
		case "/networks":
			result = []dockerObject{{Name: "approved_default", Labels: map[string]string{projectLabel: "approved", networkLabel: "default"}}}
		case "/volumes":
			result = map[string]any{"Volumes": []dockerObject{{Name: "approved_data", Labels: map[string]string{projectLabel: "approved", volumeLabel: "data"}}}}
		default:
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Error(err)
		}
	}))
	defer daemon.Close()
	config := dockerSource{EngineID: "engine-id", Name: "local", Projects: []string{"approved"}}
	data, err := readDocker(t.Context(), daemon.Client(), daemon.URL, config)
	if err != nil || len(data) != 6 || !(Report{Sequence: 1, Resources: &data}).valid() {
		t.Fatalf("invalid snapshot: %v %v", data, err)
	}
	found := false
	for _, item := range data {
		if item.Kind == "compose-project" && (item.Runtime != "docker" || item.ComposeEngineSHA256 != digest([]byte(config.EngineID))) {
			t.Fatalf("Compose project is missing the Docker release-history binding: %+v", item)
		}
		if item.Kind == "volume" && item.Parent == "compose-project:local:approved" && item.Name == "data" {
			found = true
		}
		if strings.Contains(item.ID, "private") || strings.Contains(item.ID, "unpublished") {
			t.Fatal("unapproved resource in snapshot")
		}
	}
	if !found || infoCalls.Load() != 2 {
		t.Fatalf("retained volume or engine identity check missing: %v %d", found, infoCalls.Load())
	}
	config.EngineID = "other"
	if data, err := readDocker(t.Context(), daemon.Client(), daemon.URL, config); err == nil || data != nil {
		t.Fatalf("wrong engine accepted: %v %v", data, err)
	}
}

func TestParseColimaProfiles(t *testing.T) {
	t.Parallel()
	const objects = `{"name":"dev","status":"Running","cpus":4,"memory":4294967296,"disk":64424509440,"runtime":"docker","config_path":"/private/profile"}
{"name":"other","status":"Stopped","cpus":8}`
	observed, err := parseVMs([]byte(objects), vmSource{Names: []string{"dev"}}, "colima-profile")
	if err != nil || len(observed) != 1 || observed[0].CPU != 4 || observed[0].MemoryBytes != 4294967296 ||
		observed[0].ID != "colima-profile:dev" || observed[0].State != "running" {
		t.Fatalf("invalid profile snapshot: %v %v", observed, err)
	}
	for _, bad := range []string{objects + "\n{", objects + "\n" + objects, `{"name":"other","status":"Stopped"}`} {
		if data, err := parseVMs([]byte(bad), vmSource{Names: []string{"dev"}}, "colima-profile"); err == nil || data != nil {
			t.Fatalf("incomplete vm list accepted: %v %v", data, err)
		}
	}
}

func TestLiveLocalComposeInventory(t *testing.T) {
	socket := os.Getenv("CLOUD_MANAGER_TEST_LOCAL_DOCKER_SOCKET")
	if socket == "" {
		t.Skip("local Docker test socket is required")
	}
	config := dockerSource{Socket: socket, EngineID: os.Getenv("CLOUD_MANAGER_TEST_LOCAL_DOCKER_ENGINE"),
		CollectStats: os.Getenv("CLOUD_MANAGER_TEST_LOCAL_COMPOSE_METRICS") == "1", Name: "acceptance", Projects: []string{os.Getenv("CLOUD_MANAGER_TEST_LOCAL_COMPOSE_PROJECT")}}
	expected := os.Getenv("CLOUD_MANAGER_TEST_LOCAL_COMPOSE_STATE")
	if !cleanAbsolute(config.Socket) || !validAssetID.MatchString(config.EngineID) || !validNames(config.Projects, 1) ||
		(expected != "running" && expected != "stopped") {
		t.Fatal("invalid local Compose acceptance configuration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	items, err := collectDocker(ctx, config)
	if err != nil || !(Report{Sequence: 1, Resources: &items}).valid() {
		t.Fatalf("invalid live runtime snapshot: %v", err)
	}
	kinds := map[string]string{}
	for _, item := range items {
		kinds[item.Kind] = item.State
		if item.Kind == "container" && expected == "running" && config.CollectStats &&
			(item.Utilization == nil || item.Utilization.MemoryBytes <= 0 || !item.Utilization.ValidFor(item.Kind)) {
			t.Fatalf("missing live Docker utilization: %+v", item)
		}
	}
	for _, kind := range []string{"docker-engine", "compose-project", "compose-service", "container", "volume", "network"} {
		if kinds[kind] == "" {
			t.Errorf("missing %s", kind)
		}
	}
	if kinds["container"] != expected || kinds["compose-service"] != expected || kinds["compose-project"] != expected {
		t.Fatalf("expected %s state, got %v", expected, kinds)
	}
}
