//go:build linux

package apitest

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	const lostID = "00000000-0000-4000-8000-000000000001"
	const lostOperation = editConnector + "/operations/" + lostID
	var lostReceipt atomic.Bool
	var authorizations atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == lostOperation+"/authorize" {
			authorizations.Add(1)
		}
		if r.Method == http.MethodPut && r.URL.Path == lostOperation+"/receipt" && lostReceipt.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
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
	preflights := editConnector + "/podman-preflights"
	stop := watchWorkspaceEditFixture(t, server, config)
	var catalog localruntime.PodmanTargets
	waitForPodmanFixture(t, 15*time.Second, "Podman catalog", func() bool {
		send("GET", editConnector+"/podman-targets", "admin", "", 200, &catalog)
		return len(catalog) == 1
	})
	generation := catalog[p.Name].Generation
	if generation == "" || strings.Contains(workspaceJSON(t, catalog), socket) || strings.Contains(workspaceJSON(t, catalog), image) {
		t.Fatalf("catalog omitted generation or exposed a private target")
	}
	send("GET", editConnector+"/podman-targets", "viewer", "", 403, nil)
	send("POST", editConnector+"/podman-preflight-claim", "viewer", workspaceJSON(t, catalog), 403, nil)
	ineligible := localruntime.PodmanPreflightInput{ID: "00000000-0000-4000-8000-000000000099", Profile: p.Name,
		Generation: generation, Action: "remove-volume", Resource: "data"}
	send("POST", preflights, "admin", workspaceJSON(t, ineligible), 201, nil)
	waitForPodmanFixture(t, 15*time.Second, "missing volume rejection", func() bool {
		var result localruntime.PodmanPreflightState
		send("GET", preflights+"/"+ineligible.ID, "admin", "", 200, &result)
		return result.Status == "ineligible" && result.Plan == nil
	})
	send("POST", preflights+"/"+ineligible.ID+"/submit", "admin",
		workspaceJSON(t, map[string]string{"sha256": generation}), 409, nil)
	send("GET", operations+"/"+ineligible.ID, "admin", "", 404, nil)
	for index, test := range []struct{ action, name, state string }{
		{"create-network", "private", "present"},
		{"create-volume", "data", "present"},
		{"pull-image", "hello", "present"},
		{"remove-network", "private", "absent"},
		{"remove-volume", "data", "absent"},
		{"remove-image", "hello", "absent"},
	} {
		t.Log(test.action)
		preview := localruntime.PodmanPreflightInput{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", index+1), Profile: p.Name,
			Generation: generation, Action: test.action, Resource: test.name}
		submit := preflights + "/" + preview.ID + "/submit"
		send("POST", preflights, "viewer", workspaceJSON(t, preview), 403, nil)
		send("POST", preflights, "admin", workspaceJSON(t, preview), 201, nil)
		send("POST", preflights, "admin", workspaceJSON(t, preview), 201, nil)
		modified := preview
		modified.Resource = "unregistered"
		send("POST", preflights, "admin", workspaceJSON(t, modified), 409, nil)
		send("GET", preflights+"/"+preview.ID, "reviewer", "", 403, nil)
		var checked localruntime.PodmanPreflightState
		waitForPodmanFixture(t, 15*time.Second, "Podman preflight", func() bool {
			send("GET", preflights+"/"+preview.ID, "admin", "", 200, &checked)
			if checked.Status == "ineligible" || checked.Status == "unavailable" {
				t.Fatalf("unexpected preflight result: %+v", checked)
			}
			return checked.Status == "ready" && checked.Plan != nil
		})
		plan, err := localruntime.PlanPodmanResource(t.Context(), profile, test.action, test.name)
		if err != nil || *checked.Plan != plan {
			t.Fatalf("station plan differs from preflight: %v", err)
		}
		send("GET", operations+"/"+preview.ID, "admin", "", 404, nil)
		send("POST", submit, "admin", workspaceJSON(t, map[string]string{"sha256": generation}), 409, nil)
		fingerprint := workspaceJSON(t, map[string]string{"sha256": plan.SHA256})
		send("POST", submit, "admin", fingerprint, 201, nil)
		send("POST", submit, "admin", fingerprint, 201, nil)
		body := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
		review := operations + "/" + preview.ID + "/review"
		send("PUT", review, "admin", body, 403, nil)
		send("PUT", review, "reviewer", body, 200, nil)
		var result localruntime.Operation
		if preview.ID == lostID {
			waitForPodmanFixture(t, 35*time.Second, "lost Podman write receipt", lostReceipt.Load)
			send("GET", lostOperation, "admin", "", 200, &result)
			if result.Status != "claimed" || result.WriteAuthorizedAt == nil || result.Receipt != nil {
				t.Fatalf("missing receipt changed the operation state: %+v", result)
			}
			if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations
				SET claim_until=clock_timestamp()-interval '1 second'
				WHERE (tenant_id,project_id,connector_id,operation_id)=('tenant','project','site',$1)`, lostID); err != nil {
				t.Fatal(err)
			}
		}
		for until := time.Now().Add(65 * time.Second); time.Now().Before(until); {
			send("GET", operations+"/"+preview.ID, "admin", "", 200, &result)
			if result.Receipt != nil {
				break
			}
			time.Sleep(120 * time.Millisecond)
		}
		if result.Receipt == nil || result.Receipt.State != test.state || result.WriteAuthorizedAt == nil {
			t.Fatalf("%s was not confirmed: %+v", test.action, result)
		}
		if test.action == "pull-image" {
			items, err := localruntime.InspectPodmanResources(t.Context(), profile)
			if err != nil || len(items) != 4 || items[0].State != "running" {
				t.Fatalf("managed image, network and volume were not visible together: %+v %v", items, err)
			}
			if binary := os.Getenv("CLOUD_MANAGER_TEST_PODMAN_BINARY"); binary != "" {
				checkPodmanResourceReferences(t, binary, profile, p)
			}
		}

	}
	stop()
	if !lostReceipt.Load() || authorizations.Load() != 1 {
		t.Fatalf("read-only reconciliation repeated the authorized write: %d", authorizations.Load())
	}
	items, err := localruntime.InspectPodmanResources(t.Context(), profile)
	if err != nil || len(items) != 1 || items[0].State != "running" {
		t.Fatalf("completed retirements still appear in Podman inventory: %+v %v", items, err)
	}
}

func checkPodmanResourceReferences(t *testing.T, binary, profile string, p localruntime.PodmanResourceProfile) {
	t.Helper()
	args := []string{"--remote", "--url", "unix://" + p.Socket}
	name := p.Volumes["data"]
	create := []string{"container", "create", "--name", name, "--network", p.Networks["private"].Name,
		"--volume", name + ":/site-data", "--pull=never", p.Images["hello"], "true"}
	output, err := exec.CommandContext(t.Context(), binary, append(args, create...)...).Output()
	if err != nil {
		t.Fatalf("create container referencing managed resources: %v", err)
	}
	id := strings.TrimSpace(string(output))
	if len(id) != 64 {
		t.Fatal("Podman did not return the created container ID")
	}
	defer func() {
		if err := exec.CommandContext(t.Context(), binary, append(args, "container", "rm", id)...).Run(); err != nil {
			t.Error(err)
		}
	}()
	for _, resource := range []struct{ action, name string }{
		{"remove-image", "hello"}, {"remove-network", "private"}, {"remove-volume", "data"},
	} {
		if _, err := localruntime.PlanPodmanResource(t.Context(), profile, resource.action, resource.name); !errors.Is(err, localruntime.ErrConflict) {
			t.Fatalf("%s accepted an attached resource: %v", resource.action, err)
		}
	}
}

func waitForPodmanFixture(t *testing.T, budget time.Duration, condition string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(budget); time.Now().Before(deadline); {
		if ready() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", condition)
}
