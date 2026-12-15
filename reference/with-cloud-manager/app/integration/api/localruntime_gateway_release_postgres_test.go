//go:build linux || darwin

package apitest

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const gatewayReleaseFixtureBody = "release_mode=preview"

func TestLiveGatewayReleasePreflight(t *testing.T) {
	testLiveGatewayReleasePreflight(t, false)
}

func TestLiveGatewayAdoptionPreflight(t *testing.T) {
	testLiveGatewayReleasePreflight(t, true)
}

func testLiveGatewayReleasePreflight(t *testing.T, adopting bool) {
	t.Helper()
	binary := os.Getenv("CMP_TEST_DELIVERY_CADDY")
	if binary == "" {
		t.Skip("CMP_TEST_DELIVERY_CADDY is unset")
	}
	t.Parallel()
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
	const first = "00000000-0000-4000-8000-000000000111"
	const second = "00000000-0000-4000-8000-000000000112"
	const route = editConnector + "/gateway-release"
	const operations = editConnector + "/operations"
	var lostReceipt atomic.Bool
	var authorizations atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == operations+"/"+first+"/authorize" {
			authorizations.Add(1)
		}
		if r.Method == http.MethodPut && r.URL.Path == operations+"/"+first+"/receipt" && lostReceipt.CompareAndSwap(false, true) {
			http.Error(w, "injected response loss", http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		var raw string
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	config, siteRoot, domain := startGatewayReleaseFixture(t, binary, tokens["agent"], adopting)
	stop := watchWorkspaceEditFixture(t, server, config)
	type candidate struct {
		Name       string `json:"name"`
		Version    string `json:"version"`
		Generation string `json:"generation"`
	}
	var targets map[string]candidate
	awaitLiveConnectorWorkflow(t, "gateway candidate inventory", func() bool {
		send("GET", route+"-targets", "admin", nil, 200, &targets)
		return len(targets) == 2
	})

	prepare := func(id, version, action string) localruntime.OperationPlan {
		t.Helper()
		var key, generation string
		for k, value := range targets {
			if value.Version == version {
				key, generation = k, value.Generation
			}
		}
		item := route + "-preflights/" + id
		send("POST", route+"-preflights", "admin",
			map[string]string{"id": id, "profile": key, "generation": generation}, 201, nil)
		var preview localruntime.ConnectorPreflightState
		awaitLiveConnectorWorkflow(t, "read-only Caddy plan for "+version, func() bool {
			send("GET", item, "admin", nil, 200, &preview)
			if preview.Status == "unavailable" || preview.Status == "ineligible" {
				t.Fatalf("preflight rejected the fixture profile: %s", preview.Status)
			}
			return preview.Plan != nil && preview.Status == "ready"
		})
		var manifest struct {
			Changes []delivery.GatewayReleaseChange
		}
		if err := json.Unmarshal([]byte(preview.Plan.Manifest), &manifest); err != nil ||
			len(manifest.Changes) != 1 || manifest.Changes[0].Domain != domain || manifest.Changes[0].Action != action ||
			strings.Contains(preview.Plan.Manifest, siteRoot) || strings.Contains(preview.Plan.Manifest, gatewayReleaseFixtureBody) ||
			strings.Contains(preview.Plan.Manifest, "/private") || strings.Contains(preview.Plan.Manifest, "127.0.0.1:") {
			t.Fatalf("public Caddy plan evidence is invalid: %s, %v", preview.Plan.Manifest, err)
		}
		difference := manifest.Changes[0].Diff
		if action == "adopt" {
			if preview.Plan.Action != "adopt" || difference != nil {
				t.Fatalf("adoption should change only route ownership: %+v", preview.Plan)
			}
		} else {
			before, after := 0, 1
			if action == "update" {
				before, after = 1, 2
			}
			if difference == nil || difference.Backend != (action == "add") || difference.Routing ||
				difference.Access == nil || *difference.Access != (delivery.GatewayAccessDiff{Before: before, After: after, Added: 1}) {
				t.Fatalf("incorrect access and backend diff: %+v", difference)
			}
		}
		send("POST", operations, "admin", localruntime.OperationInput{ID: id, Plan: *preview.Plan}, 400, nil)
		send("POST", item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, 201, nil)
		return *preview.Plan
	}

	action := "add"
	if adopting {
		action = "adopt"
	}
	initial := prepare(first, "v1", action)
	review := localruntime.OperationReview{SHA256: initial.SHA256, Action: "approve"}
	send("PUT", operations+"/"+first+"/review", "admin", review, 403, nil)
	send("PUT", operations+"/"+first+"/review", "reviewer", review, 200, nil)
	var legacy localruntime.OperationWork
	send("POST", editConnector+"/operation-claim", "agent", nil, 200, &legacy)
	if legacy.Mode != "idle" {
		t.Fatal("gateway release bypassed the target lease")
	}
	awaitLiveConnectorWorkflow(t, "gateway write receipt loss", lostReceipt.Load)
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE (tenant_id,project_id,connector_id,operation_id)=('tenant','project','site',$1)`, first)
	var result localruntime.Operation
	awaitLiveConnectorWorkflow(t, "read-only route reconciliation", func() bool {
		send("GET", operations+"/"+first, "admin", nil, 200, &result)
		return result.Status == "succeeded"
	})
	if authorizations.Load() != 1 || result.WriteAuthorizedAt == nil || result.Receipt == nil || result.Receipt.State != "running" {
		t.Fatalf("gateway release did not reconcile without reapplying: %+v", result)
	}
	updated := prepare(second, "v2", "update")
	stop()
	send("POST", route+"-preflight-claim", "agent", map[string]candidate{}, 200, nil)
	updateReview := localruntime.OperationReview{SHA256: updated.SHA256, Action: "approve"}
	send("PUT", operations+"/"+second+"/review", "reviewer", updateReview, 409, nil)
	send("POST", route+"-preflight-claim", "agent", targets, 200, nil)
	send("PUT", operations+"/"+second+"/review", "reviewer", updateReview, 200, nil)

	// 模拟另一个站点发布者在审批后改变同一组 Caddy 路由。
	applyGatewayReleaseFixtureChange(t, siteRoot)
	watchWorkspaceEditFixture(t, server, config)
	var rejected localruntime.Operation
	awaitLiveConnectorWorkflow(t, "stale gateway baseline rejection", func() bool {
		send("GET", operations+"/"+second, "admin", nil, 200, &rejected)
		return rejected.Status == "rejected"
	})
	if rejected.Receipt == nil || rejected.Receipt.State != "precondition_failed" || rejected.WriteAuthorizedAt != nil {
		t.Fatalf("stale Caddy route change did not produce an unauthorized precondition rejection: %+v", rejected)
	}
}

func applyGatewayReleaseFixtureChange(t *testing.T, root string) {
	t.Helper()
	var profile delivery.GatewayProfile
	if err := delivery.DecodeFile(filepath.Join(root, "gateway-one.json"), &profile); err != nil {
		t.Fatal(err)
	}
	profile.Lifecycle = ""
	profile.AccessPolicy = &delivery.GatewayAccessPolicy{DenyPathPrefixes: []string{"/independent"}}
	profilePath := filepath.Join(root, "independent.json")
	if err := os.WriteFile(profilePath, []byte(workspaceJSON(t, profile)), 0600); err != nil {
		t.Fatal(err)
	}
	applyGatewayFixture(t, profilePath)
}

func applyGatewayFixture(t *testing.T, profilePath string) {
	t.Helper()
	gateway, err := delivery.LoadGateway(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := gateway.Plan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ready, dispatched, err := gateway.Execute(t.Context(), plan, true, func(context.Context) error { return nil })
	if !ready || !dispatched || err != nil {
		t.Fatalf("independent gateway change did not apply: ready=%v dispatched=%v error=%v", ready, dispatched, err)
	}
}

func startGatewayReleaseFixture(t *testing.T, binary, token string, adopting bool) (string, string, string) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "plm-gateway-api-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove Caddy fixture: %v", err)
		}
	})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)
	bundle, err := delivery.PrepareCompose(delivery.Application{Name: "website", Version: "v1", Template: "static-site",
		Image: "example.test/python@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz", Title: "Gateway fixture"},
		delivery.ComposeTarget{Binary: "/opt/bin/docker-compose", Socket: "/run/docker.sock",
			EngineID: "engine-1", Port: upstream.Listener.Addr().(*net.TCPAddr).Port}, root)
	if err != nil {
		t.Fatal(err)
	}
	tlsServer := httptest.NewTLSServer(http.NotFoundHandler())
	cert := tlsServer.Certificate()
	key, err := x509.MarshalPKCS8PrivateKey(tlsServer.TLS.Certificates[0].PrivateKey)
	tlsServer.Close()
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	certFile := write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	keyFile := write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	bind, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := bind.Addr().(*net.TCPAddr).Port
	if err := bind.Close(); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "caddy.sock")
	domain := cert.DNSNames[0]
	profile := delivery.GatewayProfile{Name: "sites", Version: "v1", AdminSocket: socket, TLSPort: port,
		RootCA: certFile, Sites: []delivery.SiteBinding{{Domain: domain, Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")}}}
	profile.Sites[0].AccessPolicy = &delivery.GatewayAccessPolicy{DenyRequests: []delivery.GatewayRequestRule{
		{ID: "forms", PathPrefix: "/forms", Methods: []string{"POST"}, BodyContains: gatewayReleaseFixtureBody},
	}}
	first := write("gateway-one.json", []byte(workspaceJSON(t, profile)))
	profile.Version, profile.AccessPolicy = "v2", &delivery.GatewayAccessPolicy{DenyPathPrefixes: []string{"/private"}}
	second := write("gateway-two.json", []byte(workspaceJSON(t, profile)))
	raw := fmt.Appendf(nil, `{"admin":{"listen":%q},"apps":{"http":{"servers":{"sites":{"listen":[%q],"routes":[],"automatic_https":{"disable":true},"tls_connection_policies":[{}]}}},"tls":{"certificates":{"load_files":[{"certificate":%q,"key":%q}]}}}}`,
		"unix/"+socket, fmt.Sprintf("127.0.0.1:%d", port), certFile, keyFile)
	config := write("caddy.json", raw)
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, binary, "run", "--config", config)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+root, "XDG_DATA_HOME="+root)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		var terminated *exec.ExitError
		if err := cmd.Wait(); err != nil && !errors.As(err, &terminated) {
			t.Errorf("stop Caddy fixture: %v", err)
		}
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	awaitLiveConnectorWorkflow(t, "protected Caddy socket", func() bool {
		if _, err := os.Stat(socket); errors.Is(err, os.ErrNotExist) {
			return false
		} else if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(socket, 0600); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if adopting {
		applyGatewayFixture(t, first)
		makeGatewayFixtureRouteUnmanaged(t, socket)
		var adoption delivery.GatewayProfile
		if err := delivery.DecodeFile(first, &adoption); err != nil {
			t.Fatal(err)
		}
		adoption.Lifecycle = "adopt"
		write("gateway-one.json", []byte(workspaceJSON(t, adoption)))
	}
	journal := filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	tokenPath := write("token", []byte(token))
	return write("agent.json", []byte(workspaceJSON(t, map[string]any{
		"token_file": tokenPath, "gateway_release_profiles": []string{first, second},
		"operation_workers": 1, "operation_journal": journal,
	}))), root, domain
}
