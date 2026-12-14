package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveContainerGroupThreshold(t *testing.T) {
	path := os.Getenv("CMP_LIVE_CONTAINER_THRESHOLD_PROFILE")
	if path == "" {
		t.Skip("CMP_LIVE_CONTAINER_THRESHOLD_PROFILE requires an isolated Compose project")
	}
	t.Parallel()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	root := t.TempDir()
	token := filepath.Join(root, "token")
	if err := os.WriteFile(token, []byte(actors["agent"]), 0600); err != nil {
		t.Fatal(err)
	}
	config["token_file"] = token
	profile := filepath.Join(root, "profile.json")
	if err := os.WriteFile(profile, []byte(workspaceJSON(t, config)), 0600); err != nil {
		t.Fatal(err)
	}
	watchWorkspaceEditFixture(t, server, profile)
	const engine = diagnosticsSite + "/container-monitor/native"
	awaitLiveConnectorWorkflow(t, "native Compose health failure", func() bool {
		var page localruntime.ContainerSourcePage
		send("GET", containerThresholdProject+"/container-monitor/sources", "viewer", "", 200, &page)
		for _, item := range page.Items {
			if item.Engine == "native" && item.Status == "current" {
				var containers localruntime.ContainerPage
				send("GET", engine+"/containers?compose_project=plm-cthreshold", "viewer", "", 200, &containers)
				return containers.Unhealthy == 1 && containers.Total == 1
			}
		}
		return false
	})
	writer := containerThresholdWriter(t, api, actors)
	writer("PUT", engine+"/threshold-rules/plm-cthreshold", "admin", "0",
		`{"enabled":true,"minimum_containers":1,"duration_minutes":1}`, 200)
	if page := evaluateContainerThresholds(t, db, send); len(page.Items) != 0 {
		t.Fatal("a new Compose failure raised a sustained threshold prematurely")
	}
	ageContainerThresholds(t, db)
	page := evaluateContainerThresholds(t, db, send)
	if len(page.Items) != 1 || page.Items[0].SubjectID != "site/native/plm-cthreshold" || page.Items[0].Status != "open" {
		t.Fatalf("missing threshold alert from the real Compose observation: %+v", page)
	}
}
