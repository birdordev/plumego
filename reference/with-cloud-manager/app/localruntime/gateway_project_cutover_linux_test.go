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

const restoredProjectDomain = "recovered.example.test"
const siblingProjectDomain = "sibling.example.test"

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
	run := func(plan OperationPlan, execute bool, gate operationGate, want string, dispatched, failed bool) {
		t.Helper()
		now := time.Now()
		state, sent, err := gatewayReleaseOperation(ctx, cfg, Operation{OperationInput: OperationInput{ID: "project-cutover", Plan: plan},
			WriteAuthorizedAt: &now}, execute, gate)
		if state != want || sent != dispatched || (err != nil) != failed {
			t.Fatalf("cutover: %q %t %v; want %q %t failed=%t", state, sent, err, want, dispatched, failed)
		}
	}
	stale := prepare()
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", "--", unit).Run(); err != nil {
		t.Fatal(err)
	}
	run(stale, true, allow, "", false, true)
	plan := prepare()
	deny := errors.New("authorization revoked")
	run(plan, true, func(context.Context) error { return deny }, "", false, true)
	check("old")
	var release delivery.ProjectReleaseProfile
	if err := delivery.DecodeFile(releasePath, &release); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(release.Configuration.Work, ".gateway-failure")
	run(plan, true, func(context.Context) error {
		return os.WriteFile(broken, []byte("reject gateway probe"), 0644)
	}, gatewayReleaseReverted, true, true)
	check("old")
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	final := prepare()
	run(final, true, allow, "running", true, false)
	run(final, false, nil, "running", false, false)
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
