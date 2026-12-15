package localruntime

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

const (
	restoredProjectDomain = "recovered.example.test"
	siblingProjectDomain  = "sibling.example.test"
	cutoverFixtureScope   = "tenant\x00project\x00test-connector"
)

func verifyRestoredNativeProjectCutover(t *testing.T, ctx context.Context, caddy, releasePath, unit, readiness string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	oldUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body := "old"
		if strings.HasPrefix(req.Host, siblingProjectDomain) {
			body = "sibling"
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Error(err)
		}
	}))
	defer oldUpstream.Close()
	before, caPath := startProjectCutoverGateway(t, ctx, root, caddy, oldUpstream.Listener.Addr().(*net.TCPAddr).Port)
	beforePath := filepath.Join(root, "before.json")
	retirementFixtureJSON(t, beforePath, before)
	current, err := delivery.LoadGateway(beforePath)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := current.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(ctx context.Context) error { return ctx.Err() }
	if ok, sent, err := current.Execute(ctx, initial, true, allow); !ok || !sent || err != nil {
		t.Fatalf("initial routes: %t %t %v", ok, sent, err)
	}
	web, mainURL := ingressFixtureClient(t, caPath, restoredProjectDomain, before.TLSPort)
	sibling, siblingURL := ingressFixtureClient(t, caPath, siblingProjectDomain, before.TLSPort)
	defer web.CloseIdleConnections()
	defer sibling.CloseIdleConnections()
	check := func(main string) {
		t.Helper()
		assertGatewayProjectBody(t, web, mainURL+"/", main)
		assertGatewayProjectBody(t, sibling, siblingURL+"/", "sibling")
	}
	check("old")
	descriptor, err := delivery.DescribeProjectRelease(releasePath)
	if err != nil {
		t.Fatal(err)
	}
	after := before
	after.Sites = append([]delivery.SiteBinding(nil), before.Sites...)
	after.Version = "origin-v2"
	after.Sites[0] = delivery.SiteBinding{Domain: restoredProjectDomain, NativeProject: &delivery.GatewayProjectBinding{
		Profile: releasePath, ArtifactSHA256: descriptor.ArtifactSHA256, FragmentSHA256: descriptor.FragmentSHA256,
	}}
	afterPath := filepath.Join(root, "after.json")
	retirementFixtureJSON(t, afterPath, after)
	journalPath := filepath.Join(root, "operation-journal")
	if err := os.Mkdir(journalPath, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{GatewayReleaseProfiles: []string{afterPath}}
	prepare := func() OperationPlan {
		t.Helper()
		targets, loaded, err := loadGatewayReleaseCatalog(ctx, cfg.GatewayReleaseProfiles)
		if err != nil || len(targets) != 1 {
			t.Fatalf("project route catalog: %v", err)
		}
		for key, target := range targets {
			p, err := prepareGatewayRelease(ctx, loaded[key], target)
			if err != nil {
				t.Fatalf("project route preflight: %v", err)
			}
			m, ok := p.gatewayReleaseManifest()
			if !ok || len(m.Changes) != 1 || m.Changes[0].Domain != restoredProjectDomain ||
				len(m.ProjectOrigins) != 1 || m.ProjectOrigins[0].Project != descriptor.Name {
				t.Fatalf("unexpected project route scope: %+v", m)
			}
			return *p
		}
		t.Fatal("missing native origin")
		return OperationPlan{}
	}
	run := func(id string, plan OperationPlan, execute bool, gate operationGate, want string, dispatched, failed bool) {
		t.Helper()
		journal, err := openOperationJournal(journalPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := journal.root.Close(); err != nil {
				t.Error(err)
			}
		}()
		connector := agent{config: cfg, journal: journal, journalScope: cutoverFixtureScope}
		now := time.Now()
		op := Operation{OperationInput: OperationInput{ID: id, Plan: plan}, WriteAuthorizedAt: &now}
		if !execute {
			op.Status = operationUncertain
		}
		state, sent, err := connector.gatewayReleaseOperation(ctx, op, execute, gate)
		if state != want || sent != dispatched || (err != nil) != failed {
			t.Fatalf("cutover: %q %t %v; want %q %t failed=%t", state, sent, err, want, dispatched, failed)
		}
	}
	stale := prepare()
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", "--", unit).Run(); err != nil {
		t.Fatal(err)
	}
	run("cutover-stale", stale, true, allow, "", false, true)
	plan := prepare()
	deny := errors.New("authorization revoked")
	run("cutover-denied", plan, true, func(context.Context) error { return deny }, "", false, true)
	check("old")
	var release delivery.ProjectReleaseProfile
	if err := delivery.DecodeFile(releasePath, &release); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(release.Configuration.Work, ".gateway-failure")
	const failedID = "cutover-reverted"
	run(failedID, plan, true, func(context.Context) error {
		return os.WriteFile(broken, []byte("reject gateway probe"), 0644)
	}, gatewayReleaseReverted, true, true)
	check("old")
	revision := ingressFixtureCaddyRevision(t, before.AdminSocket)
	now := time.Now()
	observation := filepath.Join(root, "observe-recovery.json")
	retirementFixtureJSON(t, observation, cutoverObservationFixture{Profile: afterPath, Journal: journalPath,
		Operation: Operation{OperationInput: OperationInput{ID: failedID, Plan: plan},
			Status: operationUncertain, WriteAuthorizedAt: &now}})
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	observeAfterRestart := func() {
		t.Helper()
		command := exec.CommandContext(ctx, program, "-test.run", "^TestObserveGatewayCutoverInNewProcess$")
		command.Env = append(os.Environ(), "CMP_TEST_GATEWAY_OBSERVATION="+observation)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("cutover observation in new process: %v\n%s", err, output)
		}
	}
	observeAfterRestart()
	// 模拟网关已回退，而连接器在保存最终检查点前退出。
	proof := filepath.Join(journalPath, "gateway-rollback-"+digest([]byte(cutoverFixtureScope+"\x00"+failedID))+".verified")
	parked := filepath.Join(root, "verified-rollback")
	if err := os.Rename(proof, parked); err != nil {
		t.Fatal(err)
	}
	observeAfterRestart()
	if ingressFixtureCaddyRevision(t, before.AdminSocket) != revision {
		t.Fatal("observing the rollback changed gateway routes")
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	final := prepare()
	run("cutover-final", final, true, allow, "running", true, false)
	run("cutover-final", final, false, nil, "running", false, false)
	run(failedID, plan, false, nil, "", false, true)
	if err := os.Rename(parked, proof); err != nil {
		t.Fatal(err)
	}
	run(failedID, plan, false, nil, gatewayReleaseReverted, false, false)
	assertGatewayProjectBody(t, sibling, siblingURL+"/", "sibling")
	probe, err := url.Parse(readiness)
	if err != nil {
		t.Fatal(err)
	}
	assertGatewayProjectBody(t, web, mainURL+probe.Path+"/state", string([]byte{0, 1, 255, 3}))
	if path := os.Getenv("CMP_TEST_PROJECT_GATEWAY_PLAN"); path != "" {
		retirementFixtureJSON(t, path, final)
	}
}

type cutoverObservationFixture struct {
	Profile   string
	Journal   string
	Operation Operation
}

func TestObserveGatewayCutoverInNewProcess(t *testing.T) {
	path := os.Getenv("CMP_TEST_GATEWAY_OBSERVATION")
	if path == "" {
		t.Skip("CMP_TEST_GATEWAY_OBSERVATION is unset")
	}
	var fixture cutoverObservationFixture
	if err := delivery.DecodeFile(path, &fixture); err != nil {
		t.Fatal(err)
	}
	journal, err := openOperationJournal(fixture.Journal)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := journal.root.Close(); err != nil {
			t.Error(err)
		}
	}()
	connector := agent{config: collectorConfig{GatewayReleaseProfiles: []string{fixture.Profile}},
		journal: journal, journalScope: cutoverFixtureScope}
	state, sent, err := connector.gatewayReleaseOperation(t.Context(), fixture.Operation, false, nil)
	if state != gatewayReleaseReverted || sent || err != nil {
		t.Fatalf("gateway observation: %q %t %v", state, sent, err)
	}
}

func startProjectCutoverGateway(t *testing.T, ctx context.Context, root, caddy string, port int) (delivery.GatewayProfile, string) {
	t.Helper()
	caPath, issue := certificateBindingFixtureCA(t, root)
	_, first := issue(restoredProjectDomain, "main", 2)
	_, second := issue(siblingProjectDomain, "sibling", 3)
	bundle, err := delivery.PrepareCompose(delivery.Application{Name: "gateway-old", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz"},
		delivery.ComposeTarget{Binary: "/usr/bin/docker", Socket: "/var/run/docker.sock", EngineID: "fixture", Port: port}, root)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "origin-v1", AdminSocket: filepath.Join(root, "caddy.sock"),
		TLSPort: retirementFixturePort(t), RootCA: caPath, Sites: []delivery.SiteBinding{
			{Domain: restoredProjectDomain, Bundle: bundlePath}, {Domain: siblingProjectDomain, Bundle: bundlePath},
		}}
	config := map[string]any{
		"admin": map[string]string{"listen": "unix/" + profile.AdminSocket},
		"apps": map[string]any{
			"http": map[string]any{"servers": map[string]any{profile.Name: map[string]any{
				"listen": []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(profile.TLSPort))}, "routes": []any{},
				"automatic_https": map[string]bool{"disable": true}, "tls_connection_policies": []map[string]any{{}},
			}}},
			"tls": map[string]any{"certificates": map[string]any{"load_files": []map[string]string{
				{"certificate": filepath.Join(first, "certificate.pem"), "key": filepath.Join(first, "private-key.pem")},
				{"certificate": filepath.Join(second, "certificate.pem"), "key": filepath.Join(second, "private-key.pem")},
			}}},
		},
	}
	startCertificateFixtureCaddy(t, ctx, root, caddy, profile.AdminSocket, config)
	return profile, caPath
}

func assertGatewayProjectBody(t *testing.T, client *http.Client, target, expected string) {
	t.Helper()
	response, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 1024))
	if err := errors.Join(readErr, response.Body.Close()); err != nil || response.StatusCode != http.StatusOK || string(body) != expected {
		t.Fatalf("gateway body: got %d %q %v, want %q", response.StatusCode, body, err, expected)
	}
}
