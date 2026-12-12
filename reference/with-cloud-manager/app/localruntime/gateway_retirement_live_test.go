package localruntime

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveManagedSiteRetirement(t *testing.T) {
	docker, socket := os.Getenv("CMP_TEST_RETIRE_DOCKER"), os.Getenv("CMP_TEST_RETIRE_SOCKET")
	compose := os.Getenv("CMP_TEST_RETIRE_COMPOSE")
	caddy := os.Getenv("CMP_TEST_RETIRE_CADDY")
	webImage, pgImage := os.Getenv("CMP_TEST_RETIRE_WEB_IMAGE"), os.Getenv("CMP_TEST_RETIRE_PG_IMAGE")
	if docker == "" || compose == "" || socket == "" || caddy == "" || webImage == "" || pgImage == "" {
		t.Skip("requires a disposable Compose engine, Caddy, and preloaded pinned images")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root, err := os.MkdirTemp("", "site-retire-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	name := "retire-" + strings.ToLower(rand.Text())
	volume := name + "-secrets"
	native := func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, docker, append([]string{"--host", "unix://" + socket}, args...)...)
	}
	run := func(args ...string) string {
		t.Helper()
		body, err := native(ctx, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture Docker operation %s: %v %s", args[0], err, body)
		}
		return strings.TrimSpace(string(body))
	}
	run("volume", "create", volume)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(t.Context()), 20*time.Second)
		defer stop()
		for _, suffix := range []string{"-web-1", "-database-1"} {
			_ = native(cleanup, "rm", "-fv", name+suffix).Run()
		}
		_ = native(cleanup, "network", "rm", name+"_default").Run()
		_ = native(cleanup, "volume", "rm", volume, name+"-database").Run()
	})
	run("run", "--rm", "--network", "none", "-v", volume+":/credentials", "--entrypoint", "sh", pgImage,
		"-c", "printf %s site-retirement-fixture >/credentials/password; chmod 444 /credentials/password")
	engine := run("info", "--format", "{{.ID}}")
	app := delivery.Application{Name: name, Version: "v1", Template: "web-postgres", Image: webImage, Port: 8080, HealthPath: "/index.html",
		Database: &delivery.Database{Image: pgImage, Name: "fixture", User: "fixture", Credentials: volume}}
	target := delivery.ComposeTarget{Binary: compose, Socket: socket, EngineID: engine, Port: retirementFixturePort(t)}
	bundle, err := delivery.PrepareCompose(app, target, root)
	if err != nil {
		t.Fatal(err)
	}
	config := collectorConfig{ComposeProfiles: []string{bundle.Profile}, Docker: &dockerSource{Socket: socket, EngineID: engine, Projects: []string{name}}}
	install := retirementComposePlan(t, ctx, bundle.Profile, name, "install")
	allow := func(context.Context) error { return nil }
	if state, dispatched, err := composeOperation(ctx, config, install, true, allow); state != "running" || !dispatched || err != nil {
		t.Fatalf("fixture did not install: %q %t %v", state, dispatched, err)
	}
	run("exec", name+"-database-1", "psql", "-U", "fixture", "-d", "fixture", "-v", "ON_ERROR_STOP=1", "-c",
		"CREATE TABLE recovery_check (id int primary key); INSERT INTO recovery_check VALUES (7)")
	bundlePath := filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
	point := retirementRecoveryPoint(t, ctx, root, docker, bundle, bundlePath)
	planStop := retirementComposePlan(t, ctx, bundle.Profile, name, "stop")
	gatewayPath, profiles := retirementCaddy(t, ctx, root, caddy, bundlePath)
	config.GatewayProfiles = []string{gatewayPath}
	gateway, err := delivery.LoadGateway(gatewayPath)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if route, written := gateway.Execute(ctx, initial, true, allow); !route || !written {
		t.Fatal("fixture Caddy route was not installed")
	}
	domain := profiles.Sites[0].Domain
	if body := retirementGatewayBody(t, ctx, profiles, domain); !strings.Contains(body, "Welcome to nginx") {
		t.Fatal("Caddy did not proxy the application response")
	}
	profiles.Lifecycle, profiles.Version = "retire", "v2"
	profiles.RetireDomains, profiles.Sites = []string{domain}, []delivery.SiteBinding{}
	profiles.Retirement = &delivery.GatewayRetirement{ReclaimRuntime: os.Getenv("CMP_TEST_RETIRE_RECLAIM") == "1", Bundle: bundlePath, Repository: filepath.Join(root, "snapshots"),
		RecoveryPoint: point.Point.ID, RecoverySHA256: point.SHA256, StopSHA256: planStop.Plan.SHA256, StopArtifactSHA256: planStop.Plan.ArtifactSHA256}
	retirementFixtureJSON(t, gatewayPath, profiles)
	retire := retirementGatewayPlan(t, ctx, gatewayPath)
	deny := func(context.Context) error { return errors.New("approval absent") }
	if state, dispatched, err := gatewayOperation(ctx, config, retire, true, deny); state != "" || dispatched || err != nil {
		t.Fatalf("unapproved retirement dispatched: %q %t", state, dispatched)
	}
	if _, err := gateway.CheckTLS(ctx, 0); err != nil {
		t.Fatalf("unapproved operation changed the gateway: %v", err)
	}
	authorizations := 0
	cutOnly := func(context.Context) error {
		authorizations++
		if authorizations != 1 {
			return errors.New("operation lease lost")
		}
		return nil
	}
	if state, dispatched, err := gatewayOperation(ctx, config, retire, true, cutOnly); state != "" || !dispatched || authorizations != 2 || err == nil || operationFailurePhases(err) != "authorization" {
		t.Fatalf("partial retirement did not record the route write: %q %t %d", state, dispatched, authorizations)
	}
	if body := retirementGatewayBody(t, ctx, profiles, domain); strings.Contains(body, "Welcome to nginx") {
		t.Fatal("retired domain still proxies to the site")
	}
	if state, wrote, err := composeOperation(ctx, config, planStop, false, nil); state != "running" || wrote || err != nil {
		t.Fatal("Compose changed despite the lost lease")
	}
	if state, wrote, err := gatewayOperation(ctx, config, retire, false, nil); state != "" || wrote || err != nil {
		t.Fatal("read-only reconciliation stopped the site")
	}
	continuation := retirementGatewayPlan(t, ctx, gatewayPath)
	if continuation.Plan.SHA256 == retire.Plan.SHA256 {
		t.Fatal("continuation did not bind the new gateway baseline")
	}
	if state, wrote, err := gatewayOperation(ctx, config, continuation, true, allow); state != "retired" || !wrote || err != nil {
		t.Fatalf("continuation did not stop the site: %q %t %v", state, wrote, err)
	}
	if state, wrote, err := gatewayOperation(ctx, config, continuation, false, nil); state != "retired" || wrote || err != nil {
		t.Fatalf("retirement did not reconcile: %q %t %v", state, wrote, err)
	}
	if profiles.Retirement.ReclaimRuntime {
		if containers := run("ps", "-aq", "--filter", "label="+projectLabel+"="+name); containers != "" {
			t.Fatal("retired service containers still exist")
		}
		if networks := run("network", "ls", "-q", "--filter", "label="+projectLabel+"="+name); networks != "" {
			t.Fatal("retired project network still exists")
		}
	}
	run("volume", "inspect", name+"-database")
	if _, err := delivery.VerifySiteRecoveryPoint(ctx, profiles.Retirement.Repository, point.Point.ID, point.SHA256); err != nil {
		t.Fatalf("retirement released the protected recovery point: %v", err)
	}
}

func retirementGatewayBody(t *testing.T, ctx context.Context, profile delivery.GatewayProfile, domain string) string {
	t.Helper()
	cert, err := os.ReadFile(profile.RootCA)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("invalid fixture CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: domain, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/index.html", profile.TLSPort), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = domain
	res, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func retirementComposePlan(t *testing.T, ctx context.Context, profile, name, action string) Operation {
	t.Helper()
	var output strings.Builder
	var preview ComposePlan
	if err := RunCompose(ctx, []string{"plan", profile, name, action}, &output); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(output.String()), &preview); err != nil {
		t.Fatal(err)
	}
	return Operation{OperationInput: OperationInput{ID: action, Plan: OperationPlan{
		Kind: "compose", Target: name, Version: preview.Version, Action: action, SHA256: preview.PlanSHA256, ArtifactSHA256: preview.ArtifactDigest(),
	}}}
}

func retirementRecoveryPoint(t *testing.T, ctx context.Context, root, docker string, bundle delivery.ComposeBundle, path string) delivery.SiteRecoveryReceipt {
	t.Helper()
	repo, files := filepath.Join(root, "snapshots"), filepath.Join(root, "content")
	for _, dir := range []string{repo, files} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(files, "index.html"), []byte("test retirement"), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	filesProfile := filepath.Join(root, "files.json")
	retirementFixtureJSON(t, filesProfile, delivery.FilesBackupProfile{Name: bundle.Application.Name, Root: files, Repository: repo, BackupID: "before-files"})
	if _, err := delivery.BackupWebsiteFiles(ctx, filesProfile); err != nil {
		t.Fatal(err)
	}
	dbProfile := filepath.Join(root, "database.json")
	retirementFixtureJSON(t, dbProfile, delivery.DatabaseProfile{Name: bundle.Application.Name, Version: bundle.Application.Version,
		Bundle: path, DockerBinary: docker, BackupRoot: repo, BackupID: "before-database"})
	if _, err := delivery.BackupPostgresStream(ctx, dbProfile); err != nil {
		t.Fatal(err)
	}
	pointProfile := filepath.Join(root, "point.json")
	retirementFixtureJSON(t, pointProfile, delivery.SiteRecoveryProfile{ID: "before-retire", Repository: repo, Bundle: path,
		FilesBackup: "before-files", DatabaseBackup: "before-database", WindowStart: start, WindowEnd: time.Now()})
	point, err := delivery.RecordSiteRecoveryPoint(ctx, pointProfile)
	if err != nil {
		t.Fatal(err)
	}
	return point
}

func retirementGatewayPlan(t *testing.T, ctx context.Context, path string) Operation {
	t.Helper()
	gateway, err := delivery.LoadGateway(path)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return Operation{OperationInput: OperationInput{ID: "retire", Plan: OperationPlan{Kind: "site-gateway", Action: "retire",
		Target: preview.Name, Version: preview.Version, SHA256: preview.SHA256, BaselineSHA256: preview.BaselineSHA256, ArtifactSHA256: preview.ArtifactSHA256}}}
}

func retirementCaddy(t *testing.T, ctx context.Context, root, binary, bundlePath string) (string, delivery.GatewayProfile) {
	t.Helper()
	probe := httptest.NewTLSServer(http.NotFoundHandler())
	cert := probe.Certificate()
	private, err := x509.MarshalPKCS8PrivateKey(probe.TLS.Certificates[0].PrivateKey)
	probe.Close()
	if err != nil {
		t.Fatal(err)
	}
	ca, key := filepath.Join(root, "cert.pem"), filepath.Join(root, "key.pem")
	for _, file := range []struct {
		path, kind string
		data       []byte
	}{{ca, "CERTIFICATE", cert.Raw}, {key, "PRIVATE KEY", private}} {
		if err := os.WriteFile(file.path, pem.EncodeToMemory(&pem.Block{Type: file.kind, Bytes: file.data}), 0600); err != nil {
			t.Fatal(err)
		}
	}
	profile := delivery.GatewayProfile{Name: "sites", Version: "v1", AdminSocket: filepath.Join(root, "caddy.sock"),
		TLSPort: retirementFixturePort(t), RootCA: ca, Sites: []delivery.SiteBinding{{Domain: cert.DNSNames[0], Bundle: bundlePath}}}
	path, config := filepath.Join(root, "gateway.json"), filepath.Join(root, "caddy.json")
	retirementFixtureJSON(t, path, profile)
	retirementFixtureJSON(t, config, json.RawMessage(fmt.Appendf(nil, `{"admin":{"listen":%q},"apps":{"http":{"servers":{"sites":{"listen":[%q],"routes":[],"automatic_https":{"disable":true},"tls_connection_policies":[{}]}}},"tls":{"certificates":{"load_files":[{"certificate":%q,"key":%q}]}}}}`,
		"unix/"+profile.AdminSocket, fmt.Sprintf("127.0.0.1:%d", profile.TLSPort), ca, key)))
	command := exec.CommandContext(ctx, binary, "run", "--config", config)
	command.Env = append(os.Environ(), "XDG_CONFIG_HOME="+root, "XDG_DATA_HOME="+root)
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := os.Chmod(profile.AdminSocket, 0600); err == nil {
			return path, profile
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("retirement fixture Caddy did not start")
	return "", profile
}

func retirementFixturePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func retirementFixtureJSON(t *testing.T, path string, value any) {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
}
