//go:build linux

package apitest

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveComposeVersionApproval(t *testing.T) {
	socket := os.Getenv("CMP_TEST_COMPOSE_APPROVAL_SOCKET")
	if socket == "" {
		t.Skip("requires a disposable rootless Podman engine and PostgreSQL database")
	}
	if os.Geteuid() <= 0 || os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("requires non-root identity and control database")
	}
	rootless, err := exec.CommandContext(t.Context(), "podman", "--remote", "--url", "unix://"+socket, "info", "--format", "{{.Host.Security.Rootless}}").Output()
	if err != nil || strings.TrimSpace(string(rootless)) != "true" {
		t.Fatalf("rootless engine required: %v", err)
	}
	engine, err := localruntime.NativeEngineIdentity(t.Context(), "podman", socket)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	project := "verify-" + strings.ToLower(rand.Text()[:10])
	target := delivery.ComposeTarget{Runtime: "podman", Socket: socket, EngineID: engine, Binary: os.Getenv("CMP_TEST_COMPOSE_APPROVAL_BINARY"), Port: 18982}
	var profiles []string
	var catalog []map[string]any
	for _, version := range []string{"v1", "v2", "wrong"} {
		actions := []string{"recreate"}
		if version == "v1" {
			actions = []string{"install", "rollback", "stop", "uninstall"}
		}
		app := delivery.Application{Name: project, Template: "web", Version: version, Port: 8080, HealthPath: "/version", ReadinessVersion: version,
			Image: os.Getenv("CMP_TEST_COMPOSE_APPROVAL_" + strings.ToUpper(version))}
		bundle, err := delivery.PrepareCompose(app, target, root)
		if err != nil {
			t.Fatal(err)
		}
		profiles = append(profiles, bundle.Profile)
		catalog = append(catalog, map[string]any{"bundle": filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), "actions": actions})
	}
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, tokens)
	token, journal, config := filepath.Join(root, "token"), filepath.Join(root, "journal"), filepath.Join(root, "agent.json")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte(tokens["agent"]), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"token_file": token, "operation_workers": 1, "operation_journal": journal, "compose_profiles": profiles, "compose_catalog": catalog,
		"podman_compose": []map[string]any{{"socket": socket, "engine_id": engine, "projects": []string{project}}}}
	if err := os.WriteFile(config, []byte(workspaceJSON(t, cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	const ops = editConnector + "/operations/"
	const pre = editConnector + "/compose-preflights"
	type interruption struct {
		lost   atomic.Pointer[localruntime.OperationReceipt]
		writes atomic.Int32
	}
	interrupted := map[string]*interruption{
		"00000000-0000-4000-8000-000000000002": {},
		"00000000-0000-4000-8000-000000000003": {},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for id, item := range interrupted {
			if r.URL.Path == ops+id+"/authorize" {
				item.writes.Add(1)
			}
			if r.Method == "PUT" && r.URL.Path == ops+id+"/receipt" && item.lost.Load() == nil {
				var receipt localruntime.OperationReceipt
				if err := json.NewDecoder(r.Body).Decode(&receipt); err != nil {
					t.Error(err)
					http.Error(w, "invalid receipt", 400)
					return
				}
				if !item.lost.CompareAndSwap(nil, &receipt) {
					t.Error("concurrent receipt")
				}
				http.Error(w, "fixture lost receipt", 503)
				return
			}
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", workspaceJSON(t, localruntime.Registration{ID: "site", Agent: "agent"}), 201, nil)
	watchLocalRuntimeFixture(t, server, config, os.Stderr)
	for i, step := range []struct{ version, action, status, state string }{
		{"v1", "install", "succeeded", "running"}, {"v2", "recreate", "succeeded", "running"},
		{"wrong", "recreate", "rejected", "compose_version_mismatch"}, {"v1", "rollback", "succeeded", "running"},
		{"v1", "stop", "succeeded", "stopped"}, {"v1", "uninstall", "succeeded", "uninstalled"},
	} {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		t.Log(step.version, step.action)
		var key, generation string
		awaitLiveConnectorWorkflow(t, "catalog", func() bool {
			var items map[string]struct{ Version, Action, Generation string }
			send("GET", editConnector+"/compose-targets", "admin", "", 200, &items)
			for k, v := range items {
				if v.Action == step.action && v.Version == step.version {
					key, generation = k, v.Generation
					return true
				}
			}
			return false
		})
		send("POST", pre, "admin", workspaceJSON(t, map[string]string{"id": id, "profile": key, "generation": generation}), 201, nil)
		var preview localruntime.ConnectorPreflightState
		awaitLiveConnectorWorkflow(t, "preview", func() bool {
			send("GET", pre+"/"+id, "admin", "", 200, &preview)
			if preview.Status == "ineligible" || preview.Status == "unavailable" {
				t.Fatal(preview.Status)
			}
			return preview.Status == "ready" && preview.Plan != nil
		})
		if step.action != "uninstall" && !strings.Contains(preview.Plan.Manifest, `"readiness_version":"`+step.version+`"`) {
			t.Fatal("missing approved business version")
		}
		send("POST", pre+"/"+id+"/submit", "admin", workspaceJSON(t, map[string]string{"sha256": preview.Plan.SHA256}), 201, nil)
		review := workspaceJSON(t, localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"})
		send("PUT", ops+id+"/review", "admin", review, 403, nil)
		send("PUT", ops+id+"/review", "reviewer", review, 200, nil)
		item := interrupted[id]
		if item != nil {
			awaitLiveConnectorWorkflow(t, "lost receipt", func() bool { return item.lost.Load() != nil })
			original := item.lost.Load()
			if original.Status != step.status || original.State != step.state || original.Compose == nil {
				t.Fatalf("unexpected first receipt: %s/%s", original.Status, original.State)
			}
			diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second' WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, id)
		}
		awaitLiveConnectorWorkflow(t, step.action, func() bool {
			var op localruntime.Operation
			send("GET", ops+id, "admin", "", 200, &op)
			if op.Status == "succeeded" || op.Status == "rejected" {
				if op.Status != step.status || op.Receipt == nil || op.Receipt.State != step.state || op.Receipt.Compose == nil {
					t.Fatalf("unexpected result for %s: %s", step.action, op.Status)
				}
				if item != nil && (item.writes.Load() != 1 || !reflect.DeepEqual(op.Receipt.Compose, item.lost.Load().Compose)) {
					t.Fatal("readback repeated a write authorization or returned different instance evidence")
				}
				return true
			}
			return false
		})
	}
}
