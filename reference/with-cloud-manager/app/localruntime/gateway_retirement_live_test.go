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
	if state, dispatched, _, err := composeOperation(ctx, config, install, true, allow); state != "running" || !dispatched || err != nil {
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
	if route, written, err := gateway.Execute(ctx, initial, true, allow); !route || !written || err != nil {
		t.Fatal("fixture Caddy route was not installed")
	}
	domain := profiles.Sites[0].Domain
	if body := retirementGatewayBody(t, ctx, profiles, domain); !strings.Contains(body, "Welcome to nginx") {
		t.Fatal("Caddy did not proxy the application response")
	}
	profiles.Lifecycle, profiles.Version = "retire", "v2"
	profiles.RetireDomains, profiles.Sites = []string{domain}, []delivery.SiteBinding{}
	protectUntil := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	profiles.Retirement = &delivery.GatewayRetirement{ProtectUntil: &protectUntil, ReclaimRuntime: os.Getenv("CMP_TEST_RETIRE_RECLAIM") == "1", Bundle: bundlePath, Repository: filepath.Join(root, "snapshots"),
		RecoveryPoint: point.Point.ID, RecoverySHA256: point.SHA256, StopSHA256: planStop.Plan.SHA256, StopArtifactSHA256: planStop.Plan.ArtifactSHA256}
	profiles.Retirement.ConsoleRecoveryPoints = []string{point.Point.ID, "missing-point"}
	retirementFixtureJSON(t, gatewayPath, profiles)
	targets, _, catalogErr := retirementTargets(ctx, config.GatewayProfiles)
	catalog := targets[profiles.Name+"/"+profiles.Version]
	if catalogErr == nil || len(catalog.RecoveryPoints) != 1 || catalog.RecoveryPoints[0].ID != point.Point.ID {
		t.Fatalf("catalog did not exclude missing recovery point: %#v %v", catalog, catalogErr)
	}
	selected := RetirementPreflightInput{Profile: catalog.Key(), GatewayRetirementSelection: delivery.GatewayRetirementSelection{
		Generation: catalog.Generation, RecoveryPoint: point.Point.ID, RecoverySHA: point.SHA256, ProtectUntil: protectUntil.Add(24 * time.Hour),
	}}
	prepare := func() (Operation, error) {
		current, err := delivery.LoadGateway(gatewayPath)
		if err != nil {
			return Operation{}, err
		}
		plan, err := prepareRetirementPreflight(ctx, config, selected, current)
		if err != nil {
			return Operation{}, err
		}
		return Operation{OperationInput: OperationInput{ID: "retire", Plan: *plan}}, nil
	}
	retire, err := prepare()
	if err != nil {
		t.Fatal(err)
	}
	profiles.Retirement.ConsoleRecoveryPoints = []string{"missing-point"}
	retirementFixtureJSON(t, gatewayPath, profiles)
	if state, sent, err := gatewayOperation(ctx, config, retire, true, allow); state != "" || sent || err == nil {
		t.Fatalf("changed station policy did not block retirement: %q %t %v", state, sent, err)
	}
	profiles.Retirement.ConsoleRecoveryPoints = []string{"missing-point", point.Point.ID}
	retirementFixtureJSON(t, gatewayPath, profiles)
	if profiles.Retirement.ReclaimRuntime {
		foreign := name + "-foreign"
		run("run", "-d", "--name", foreign, "--network", name+"_default", "--entrypoint", "sleep", pgImage, "120")
		removed := false
		t.Cleanup(func() {
			if removed {
				return
			}
			cleanup, stop := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
			defer stop()
			if err := native(cleanup, "rm", "-f", foreign).Run(); err != nil {
				t.Error(err)
			}
		})
		if _, err := prepare(); err == nil {
			t.Fatal("preflight accepted a foreign network attachment")
		}
		if state, sent, err := gatewayOperation(ctx, config, retire, true, allow); state != "" || sent || err == nil {
			t.Fatalf("external network attachment did not block retirement: %q %t %v", state, sent, err)
		}
		if body := retirementGatewayBody(t, ctx, profiles, domain); !strings.Contains(body, "Welcome to nginx") {
			t.Fatal("retirement withdrew traffic while a foreign container depended on the network")
		}
		run("rm", "-f", foreign)
		removed = true
	}
	missingApproval := errors.New("approval absent")
	deny := func(context.Context) error { return missingApproval }
	if state, dispatched, err := gatewayOperation(ctx, config, retire, true, deny); state != "" || dispatched || !errors.Is(err, missingApproval) {
		t.Fatalf("unapproved retirement: %q %t %v", state, dispatched, err)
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
	if _, err := delivery.RetireSiteRecoveryPoint(ctx, profiles.Retirement.Repository, point.Point.ID, point.SHA256); !errors.Is(err, delivery.ErrRecoveryPointHeld) {
		t.Fatalf("partial retirement did not persist recovery protection: %v", err)
	}
	if body := retirementGatewayBody(t, ctx, profiles, domain); strings.Contains(body, "Welcome to nginx") {
		t.Fatal("retired domain still proxies to the site")
	}
	if state, wrote, _, err := composeOperation(ctx, config, planStop, false, nil); state != "running" || wrote || err != nil {
		t.Fatal("Compose changed despite the lost lease")
	}
	if state, wrote, err := gatewayOperation(ctx, config, retire, false, nil); state != "" || wrote || err != nil {
		t.Fatal("read-only reconciliation stopped the site")
	}
	continuation, err := prepare()
	if err != nil {
		t.Fatal(err)
	}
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
	verifyRetiredSiteRecovery(t, ctx, bundle, point, root, docker, run, native)
}

func verifyRetiredSiteRecovery(t *testing.T, ctx context.Context, source delivery.ComposeBundle, point delivery.SiteRecoveryReceipt,
	root, docker string, run func(...string) string, native func(context.Context, ...string) *exec.Cmd,
) {
	t.Helper()
	targetApp := source.Application
	targetApp.Name += "-restore"
	target := source.Target
	target.Port = retirementFixturePort(t)
	bundle, err := delivery.PrepareCompose(targetApp, target, root)
	if err != nil {
		t.Fatal(err)
	}
	container, data := targetApp.Name+"-isolated", targetApp.Name+"-database"
	run("volume", "create", data)
	var launched bool
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if launched {
			if err := native(cleanup, "rm", "-fv", container).Run(); err != nil {
				t.Error(err)
			}
		}
		if err := native(cleanup, "volume", "rm", data).Run(); err != nil {
			t.Error(err)
		}
	})
	db := targetApp.Database
	run("run", "-d", "--name", container, "--network", "none",
		"--label", projectLabel+"="+targetApp.Name, "--label", serviceLabel+"=database",
		"--label", "dev.plumego.cloud-manager.application="+targetApp.Name,
		"--label", "dev.plumego.cloud-manager.application-version="+targetApp.Version,
		"-e", "POSTGRES_DB="+db.Name, "-e", "POSTGRES_USER="+db.User, "-e", "POSTGRES_PASSWORD_FILE=/credentials/password",
		"-v", data+":/var/lib/postgresql/data", "-v", db.Credentials+":/credentials:ro", db.Image)
	launched = true
	deadline := time.Now().Add(20 * time.Second)
	for {
		err := native(ctx, "exec", container, "pg_isready", "-h", "127.0.0.1", "-U", db.User, "-d", db.Name).Run()
		if err == nil {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatalf("isolated recovery database did not start: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	repository := filepath.Join(root, "snapshots")
	dbProfile := filepath.Join(root, "restore-database.json")
	retirementFixtureJSON(t, dbProfile, delivery.DatabaseProfile{Name: targetApp.Name, Version: targetApp.Version,
		Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), DockerBinary: docker, BackupRoot: repository, BackupID: point.Point.Database.Manifest.ID})
	profile := filepath.Join(root, "restore-point.json")
	key, rpo := int64(7), int64(60000)
	retirementFixtureJSON(t, profile, delivery.SiteRecoveryDrillProfile{Name: targetApp.Name, Version: targetApp.Version,
		Repository: repository, PointID: point.Point.ID, PointSHA256: point.SHA256, DatabaseProfile: dbProfile,
		Destination: filepath.Join(root, "readback"), FailureAt: time.Now().UTC(), MaxRPOMillis: &rpo, MaxRTOMillis: 60000,
		FileSample: "index.html", FileSHA256: digest([]byte("test retirement")),
		DatabaseSample: delivery.SiteRowProbe{Table: "recovery_check", KeyColumn: "id", Column: "id", Key: &key, SHA256: digest([]byte("7"))},
	})
	approved, err := delivery.PlanSiteRecoveryDrill(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	report, wrote, err := delivery.ExecuteSiteRecoveryDrill(ctx, profile, "after-retirement", approved, true, func(context.Context) error { return nil })
	if err != nil || !wrote || !report.ObjectivesMet || report.PointSHA256 != point.SHA256 {
		t.Fatalf("protected files and database did not recover after retirement: %+v %t %v", report, wrote, err)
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
