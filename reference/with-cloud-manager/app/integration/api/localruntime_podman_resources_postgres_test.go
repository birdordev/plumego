//go:build linux

package apitest

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePodmanResources(t *testing.T) {
	socket, image := os.Getenv("CLOUD_MANAGER_TEST_PODMAN_SOCKET"), os.Getenv("CLOUD_MANAGER_TEST_PODMAN_IMAGE")
	if socket == "" || image == "" {
		t.Skip("requires a disposable Podman engine with access to the test image")
	}
	engine, err := localruntime.NativeEngineIdentity(t.Context(), "podman", socket)
	if err != nil {
		t.Fatal(err)
	}
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	send := func(method, url, actor, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: status %d want %d: %s", method, url, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	root := t.TempDir()
	journal := filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	config, profile, token := filepath.Join(root, "agent.json"), filepath.Join(root, "podman.json"), filepath.Join(root, "token")
	suffix := filepath.Base(filepath.Dir(root))
	p := localruntime.PodmanResourceProfile{Name: "engine-fixture", Socket: socket, EngineID: engine,
		Images:   map[string]string{"hello": image},
		Networks: map[string]localruntime.PodmanNetworkSpec{"private": {Name: "plumego-" + suffix, Internal: true}},
		Volumes:  map[string]string{"data": "plumego-" + suffix}}
	for path, contents := range map[string]string{
		profile: workspaceJSON(t, p), token: tokens["agent"],
		config: workspaceJSON(t, map[string]any{"token_file": token, "operation_workers": 1,
			"operation_journal": journal, "podman_resource_profiles": []string{profile}}),
	} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	operations := editConnector + "/operations"
	for _, test := range []struct{ action, name, state string }{
		{"create-network", "private", "present"},
		{"create-volume", "data", "present"},
		{"pull-image", "hello", "present"},
		{"remove-network", "private", "absent"},
		{"remove-volume", "data", "absent"},
		{"remove-image", "hello", "absent"},
	} {
		t.Log(test.action)
		plan, err := localruntime.PlanPodmanResource(t.Context(), profile, test.action, test.name)
		if err != nil {
			t.Fatal(err)
		}
		input := localruntime.OperationInput{ID: test.action, Plan: plan}
		send("POST", operations, "viewer", workspaceJSON(t, input), 403, nil)
		send("POST", operations, "admin", workspaceJSON(t, input), 201, nil)
		body := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
		review := operations + "/" + input.ID + "/review"
		send("PUT", review, "admin", body, 403, nil)
		send("PUT", review, "reviewer", body, 200, nil)
		stop := watchWorkspaceEditFixture(t, server, config)
		var result localruntime.Operation
		for until := time.Now().Add(65 * time.Second); time.Now().Before(until); {
			send("GET", operations+"/"+input.ID, "admin", "", 200, &result)
			if result.Receipt != nil {
				break
			}
			time.Sleep(120 * time.Millisecond)
		}
		stop()
		if result.Receipt == nil || result.Receipt.State != test.state || result.WriteAuthorizedAt == nil {
			t.Fatalf("%s was not confirmed: %+v", test.action, result)
		}
		if test.action == "pull-image" {
			items, err := localruntime.InspectPodmanResources(t.Context(), profile)
			if err != nil || len(items) != 4 || items[0].State != "running" {
				t.Fatalf("managed image, network and volume were not visible together: %+v %v", items, err)
			}
		}

	}
	items, err := localruntime.InspectPodmanResources(t.Context(), profile)
	if err != nil || len(items) != 1 || items[0].State != "running" {
		t.Fatalf("completed retirements still appear in Podman inventory: %+v %v", items, err)
	}
}
