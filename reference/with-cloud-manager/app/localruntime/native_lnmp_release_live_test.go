package localruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeLNMPReleaseApproval(t *testing.T) {
	if os.Getenv("CMP_TEST_NATIVE_LNMP_APPROVAL") != "1" {
		t.Skip("CMP_TEST_NATIVE_LNMP_APPROVAL requires a disposable root Linux systemd environment")
	}
	ctx := t.Context()
	site := "approval-fixture"
	traffic := os.Getenv("CMP_TEST_NATIVE_LNMP_TRAFFIC") == "1"
	if traffic {
		reserveNativeLNMPFixtureLogs(t, site)
	}
	root, err := os.MkdirTemp("", "lnmp-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(root, "profiles")
	config := filepath.Join(root, "config")
	for _, dir := range []string{private, config} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(private, 0700); err != nil {
		t.Fatal(err)
	}
	cleanupNativeLNMPFixtureUnits(t, site)
	binary := func(path string) delivery.NativeLNMPBinary {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(raw)
		return delivery.NativeLNMPBinary{Path: path, SHA256: hex.EncodeToString(hash[:])}
	}
	appPassword, adminPassword := filepath.Join(root, "app-secret"), filepath.Join(private, "admin-secret")
	if err := os.WriteFile(appPassword, []byte(rand.Text()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adminPassword, []byte(rand.Text()), 0600); err != nil {
		t.Fatal(err)
	}
	if body, err := exec.Command("/usr/bin/chown", "www-data:www-data", appPassword).CombinedOutput(); err != nil {
		t.Fatalf("set fixture password owner: %v %s", err, body)
	}
	base := delivery.NativeLNMPProfile{
		Name: site, SiteUser: "www-data", MySQLUser: "mysql", Config: config, MySQLData: filepath.Join(root, "database"),
		Password: appPassword, Database: "fixture", DBUser: "fixture", WebPort: 18181, MySQLPort: 13316,
		Nginx: binary("/usr/sbin/nginx"), PHP: binary("/usr/sbin/php-fpm8.3"), MySQL: binary("/usr/sbin/mysqld"), NginxReload: true,
	}
	var reclaimDirectory string
	if os.Getenv("CMP_TEST_NATIVE_LNMP_RECLAIM") == "1" {
		reclaimDirectory = filepath.Join(root, "active-site")
		if err := os.Mkdir(reclaimDirectory, 0755); err != nil {
			t.Fatal(err)
		}
		base.MySQLData = filepath.Join(reclaimDirectory, "database")
	}
	bootstrapSite, bootstrap := filepath.Join(private, "bootstrap-site.json"), filepath.Join(private, "bootstrap.json")
	retirementFixtureJSON(t, bootstrap, delivery.NativeLNMPDatabaseBootstrap{Site: bootstrapSite, Client: binary("/usr/bin/mysql"), AdminPassword: adminPassword})
	failingDatabase := base
	failingDatabase.MySQL = binary("/usr/bin/false")
	retirementFixtureJSON(t, bootstrapSite, failingDatabase)
	_, err = delivery.InitializeNativeLNMPDatabase(ctx, bootstrap)
	var processError *exec.ExitError
	if !errors.As(err, &processError) || processError.ExitCode() != 1 || !strings.Contains(err.Error(), "initialize data directory") {
		t.Fatalf("database initialization did not report the failed phase and exit status: %v", err)
	}
	staging, err := filepath.Glob(filepath.Join(filepath.Dir(base.MySQLData), ".lnmp-*"))
	if err != nil || len(staging) != 0 {
		t.Fatalf("failed database initialization left a staging directory: %v %v", staging, err)
	}
	retirementFixtureJSON(t, bootstrapSite, base)
	if _, err := delivery.InitializeNativeLNMPDatabase(ctx, bootstrap); err != nil {
		t.Fatal(err)
	}
	makeBundle := func(version, configDir string, healthy bool) delivery.NativeLNMPReleaseBundle {
		t.Helper()
		site := base
		site.Version, site.Config = version, configDir
		site.StructuredAccessLog = traffic && (version == "v3" || version == "v4")
		site.Content = filepath.Join(root, "public-"+version)
		if reclaimDirectory != "" && version == "v3" {
			site.Content = filepath.Join(reclaimDirectory, "public-v3")
		}
		if err := os.Mkdir(site.Content, 0755); err != nil {
			t.Fatal(err)
		}
		ready := "<?php http_response_code(503);"
		if healthy {
			ready = `<?php
if (is_file(__DIR__ . "/fixture-unavailable")) { http_response_code(503); exit; }
$db = new mysqli(getenv("DB_HOST"), getenv("DB_USER"), file_get_contents(getenv("DB_PASSWORD_FILE")), getenv("DB_NAME"), (int)getenv("DB_PORT"));
$result = $db->query("SELECT 7 AS number");
if ((int)$result->fetch_assoc()["number"] !== 7) { http_response_code(503); exit; }
echo "ready";
`
		}
		if err := os.WriteFile(filepath.Join(site.Content, "readyz.php"), []byte(ready), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(site.Content, "index.html"), []byte(version), 0644); err != nil {
			t.Fatal(err)
		}
		profile, bundle := filepath.Join(private, version+".json"), filepath.Join(private, "bundle-"+version)
		retirementFixtureJSON(t, profile, site)
		if _, err := delivery.PrepareNativeLNMP(ctx, profile, bundle); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(bundle, "receipt.json"))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		return delivery.NativeLNMPReleaseBundle{Profile: profile, Bundle: bundle, SHA256: hex.EncodeToString(digest[:])}
	}

	path := filepath.Join(private, "release.json")
	cfg := collectorConfig{NativeLNMPReleases: []string{path}}
	plan := func(bundle, current *delivery.NativeLNMPReleaseBundle, action string, reload bool) Operation {
		t.Helper()
		actions := []string{"deploy"}
		if current != nil {
			actions = append(actions, "rollback")
		}
		retirementFixtureJSON(t, path, delivery.NativeLNMPReleaseProfile{
			Candidate: *bundle, Current: current, ReloadNginx: reload, ConsoleActions: actions,
		})
		targets, paths, err := nativeLNMPTargets(ctx, cfg.NativeLNMPReleases)
		if err != nil || len(targets) != 1 {
			t.Fatalf("native LNMP target could not be published: %v", err)
		}
		var operation Operation
		for key, target := range targets {
			plan, err := prepareNativeLNMPPreflight(ctx, NativeLNMPPreflightInput{Profile: key, Generation: target.Generation, Action: action}, paths[key])
			if err != nil {
				t.Fatal(err)
			}
			operation.OperationInput = OperationInput{ID: "fixture", Plan: *plan}
		}
		return operation
	}
	allow := func(context.Context) error { return nil }
	check := func(op Operation, execute bool, gate operationGate, want string, writes bool, failure bool) {
		t.Helper()
		got, wrote, evidence, err := nativeLNMPReleaseOperation(ctx, cfg, op, execute, gate)
		if got != want || wrote != writes || (err != nil) != failure {
			t.Fatalf("native release %s execute=%t got (%q,%t,%v), want (%q,%t,error=%t)", op.Plan.Version, execute, got, wrote, err, want, writes, failure)
		}
		switch want {
		case "active", "rolled_back", delivery.NativeLNMPPreviousActive:
			status := operationSucceeded
			if want == "rolled_back" || want == delivery.NativeLNMPPreviousActive {
				status = operationRejected
			}
			receipt := OperationReceipt{SHA256: op.Plan.SHA256, Status: status, State: got, NativeLNMPRelease: evidence}
			if evidence == nil || evidence.ObservationOnly == execute || evidence.NginxRevision == "" || !op.Plan.acceptsReceipt(receipt) {
				t.Fatalf("unverified native evidence: %+v", evidence)
			}
		default:
			if evidence != nil {
				t.Fatalf("unverified release reported active evidence: %+v", evidence)
			}
		}
	}
	v1, v2, bad := makeBundle("v1", config, true), makeBundle("v2", config, true), makeBundle("bad", config, false)
	first := plan(&v1, nil, "deploy", false)
	retirementFixtureJSON(t, path, delivery.NativeLNMPReleaseProfile{Candidate: v1})
	if _, err := PlanNativeLNMPRelease(ctx, path, "deploy"); err != nil {
		t.Fatalf("fixed CLI plan was rejected: %v", err)
	}
	check(first, true, allow, "", false, true)
	retirementFixtureJSON(t, path, delivery.NativeLNMPReleaseProfile{Candidate: v1, ConsoleActions: []string{"deploy"}})
	check(first, true, func(context.Context) error { return errors.New("no approval") }, "", false, true)
	check(first, true, allow, "active", true, false)
	check(first, false, nil, "active", false, false)
	legacy := first
	originalPreview, err := delivery.ParseNativeLNMPApproval(legacy.Plan.Manifest, legacy.Plan.Version, legacy.Plan.Action)
	if err != nil || !originalPreview.ConfigDiff.NginxUnit || !originalPreview.ConfigDiff.PHPFPMUnit ||
		!originalPreview.ConfigDiff.MySQLUnit || !originalPreview.RequireReadinessEvidence {
		t.Fatalf("initial preview omitted a new service unit: %+v, %v", originalPreview.ConfigDiff, err)
	}
	withDiff := func(op Operation, diff delivery.NativeLNMPConfigDiff, legacy bool) Operation {
		t.Helper()
		preview, err := delivery.ParseNativeLNMPApproval(op.Plan.Manifest, op.Plan.Version, op.Plan.Action)
		if err != nil {
			t.Fatal(err)
		}
		preview.ConfigDiff = diff
		if legacy {
			preview.RequireReadinessEvidence = false
			preview.RequireWithdrawalEvidence = false
		}
		body, err := json.Marshal(preview)
		if err != nil {
			t.Fatal(err)
		}
		op.Plan.Manifest = string(body)
		op.Plan.SHA256 = delivery.NativeLNMPApprovalFingerprint(op.Plan.Target, op.Plan.Version, op.Plan.Action, op.Plan.BaselineSHA256, op.Plan.Manifest)
		return op
	}
	legacy = withDiff(legacy, delivery.NativeLNMPConfigDiff{}, true)
	check(legacy, false, nil, "active", false, false)
	stale := plan(&v2, &v1, "deploy", true)
	direct, err := delivery.PlanNativeLNMPRelease(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	checkUnhealthyDirectRelease(t, ctx, path, direct, filepath.Join(root, "public-v1", "fixture-unavailable"), config, base.WebPort)
	restartDatabase := func(ctx context.Context) error {
		return exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", "plumego-lnmp-"+site+"-mysql.service").Run()
	}
	if err := restartDatabase(ctx); err != nil {
		t.Fatalf("restart test database: %v", err)
	}
	if result, err := delivery.ApplyNativeLNMPRelease(ctx, path, direct.SHA256); err == nil || result.State != "planned" || result.SHA256 == direct.SHA256 {
		t.Fatalf("direct release did not reject its stale approval: %+v %v", result, err)
	}
	check(stale, true, allow, "", false, true)
	authorizedButStale := plan(&v2, &v1, "deploy", true)
	authorizationCalls := 0
	restartDuringAuthorization := func(ctx context.Context) error {
		authorizationCalls++
		if err := restartDatabase(ctx); err != nil {
			t.Fatalf("restart test database during authorization: %v", err)
		}
		return nil
	}
	check(authorizedButStale, true, restartDuringAuthorization, "", false, true)
	if authorizationCalls != 1 {
		t.Fatal("the authorized drift fixture did not reach the write authorization callback")
	}
	upgrade := plan(&v2, &v1, "deploy", true)
	preview, err := delivery.ParseNativeLNMPApproval(upgrade.Plan.Manifest, upgrade.Plan.Version, upgrade.Plan.Action)
	nginxReloadDiff := delivery.NativeLNMPConfigDiff{DocumentRoot: true, NginxConfiguration: true}
	if err != nil || preview.ConfigDiff != nginxReloadDiff || strings.Contains(upgrade.Plan.Manifest, root) ||
		strings.Contains(upgrade.Plan.Manifest, base.DBUser) {
		t.Fatalf("unsafe or inaccurate native reload preview: %+v, %v", preview.ConfigDiff, err)
	}
	tampered := nginxReloadDiff
	tampered.MySQLUnit = true
	check(withDiff(upgrade, tampered, false), true, func(context.Context) error {
		t.Fatal("tampered native configuration changes reached write authorization")
		return nil
	}, "", false, true)
	authorizedAt := time.Now()
	upgrade.WriteAuthorizedAt = &authorizedAt
	upgrade.Receipt = &OperationReceipt{Status: operationUncertain, State: delivery.NativeLNMPReloadPending, SHA256: upgrade.Plan.SHA256}
	check(upgrade, true, func(context.Context) error {
		t.Fatal("continuation reached authorization before the configuration changed")
		return nil
	}, "", false, true)
	partial, err := os.ReadFile(filepath.Join(v2.Bundle, "nginx.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "nginx.conf"), partial, 0644); err != nil {
		t.Fatal(err)
	}
	check(upgrade, false, nil, delivery.NativeLNMPReloadPending, false, false)
	check(upgrade, true, allow, "active", true, false)
	check(upgrade, false, nil, "active", false, false)
	rollback := plan(&v1, &v2, "rollback", true)
	check(rollback, true, allow, "active", true, false)
	check(rollback, false, nil, "active", false, false)
	for _, pair := range [][2]delivery.NativeLNMPReleaseBundle{{v2, v1}, {v1, v2}} {
		retirementFixtureJSON(t, path, delivery.NativeLNMPReleaseProfile{Candidate: pair[0], Current: &pair[1], ReloadNginx: true})
		planned, err := delivery.PlanNativeLNMPRelease(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if result, err := delivery.ApplyNativeLNMPRelease(ctx, path, planned.SHA256); err != nil || result.State != "active" {
			t.Fatalf("direct release with a healthy source failed: %+v %v", result, err)
		}
	}
	broken := plan(&bad, &v1, "deploy", true)
	check(broken, true, allow, "rolled_back", true, true)
	check(broken, false, nil, delivery.NativeLNMPPreviousActive, false, false)
	retirementFixtureJSON(t, path, delivery.NativeLNMPReleaseProfile{Candidate: v1, Current: &v2, ReloadNginx: true, ConsoleActions: []string{"deploy", "rollback"}})
	check(rollback, false, nil, "active", false, false)
	alternateConfig := filepath.Join(root, "config-v3")
	if reclaimDirectory != "" {
		alternateConfig = filepath.Join(reclaimDirectory, "config-v3")
	}
	if err := os.Mkdir(alternateConfig, 0755); err != nil {
		t.Fatal(err)
	}
	v3 := makeBundle("v3", alternateConfig, true)
	restart := plan(&v3, &v1, "deploy", false)
	check(restart, true, allow, "active", true, false)
	check(restart, false, nil, "active", false, false)
	if traffic {
		verifyNativeLNMPTrafficLog(t, site, base.WebPort)
	}
	retirement := reclaimDirectory != "" || os.Getenv("CMP_TEST_NATIVE_LNMP_RETIREMENT") == "1"
	if retirement || os.Getenv("CMP_TEST_NATIVE_LNMP_RECOVERY") == "1" {
		verifyNativeLNMPRecovery(t, root, private, adminPassword, base, v3, v1, binary)
	}
	if caddy := os.Getenv("CMP_TEST_DELIVERY_CADDY"); caddy != "" && !retirement {
		verifyNativeLNMPGateway(t, private, caddy, base.WebPort, v3, v1, func() delivery.NativeLNMPReleaseBundle {
			t.Helper()
			v4 := makeBundle("v4", alternateConfig, true)
			cutover := plan(&v4, &v3, "deploy", true)
			check(cutover, true, allow, "active", true, false)
			return v4
		})
	}
}

func checkUnhealthyDirectRelease(t *testing.T, ctx context.Context, profile string, approved delivery.NativeLNMPReleaseResult, marker, config string, port int) {
	t.Helper()
	readConfig := func() string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(config, "nginx.conf"))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	before := readConfig()
	// 通过独立标记注入故障，避免 PHP 字节码缓存继续执行原探针。
	if err := os.WriteFile(marker, nil, 0644); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Remove(marker); err != nil {
			t.Error(err)
		}
	}()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/readyz", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: 3 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil || response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy fixture did not return HTTP 503: status=%d err=%v", response.StatusCode, err)
	}
	assertUnhealthy := func(result delivery.NativeLNMPReleaseResult, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "HTTP 503") || result.State != "planned" || result.SHA256 != "" {
			t.Fatalf("direct release accepted an unhealthy source: %+v %v", result, err)
		}
		if readConfig() != before {
			t.Fatal("direct release replaced the running source configuration")
		}
	}
	assertUnhealthy(delivery.PlanNativeLNMPRelease(ctx, profile))
	assertUnhealthy(delivery.ApplyNativeLNMPRelease(ctx, profile, approved.SHA256))
}

func cleanupNativeLNMPFixtureUnits(t *testing.T, site string) {
	t.Helper()
	units := []string{"plumego-lnmp-" + site + "-nginx.service", "plumego-lnmp-" + site + "-php.service", "plumego-lnmp-" + site + "-mysql.service"}
	for _, unit := range units {
		if _, err := os.Lstat(filepath.Join("/etc/systemd/system", unit)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fixture unit path must be unused: %s: %v", unit, err)
		}
	}
	t.Cleanup(func() {
		for _, unit := range units {
			path := filepath.Join("/etc/systemd/system", unit)
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				t.Error(err)
				continue
			}
			if body, err := exec.Command("/usr/bin/systemctl", "stop", unit).CombinedOutput(); err != nil {
				t.Errorf("fixture unit cleanup: %v %s", err, body)
			}
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
		if err := exec.Command("/usr/bin/systemctl", "daemon-reload").Run(); err != nil {
			t.Error(err)
		}
	})
}

func TestNativeLNMPCollectorRequiresWorkersAndJournal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "collector.json")
	cfg := collectorConfig{
		TokenFile: filepath.Join(dir, "token"), OperationJournal: filepath.Join(dir, "journal"),
		NativeLNMPReleases: []string{filepath.Join(dir, "release.json")},
	}
	retirementFixtureJSON(t, path, cfg)
	if _, err := readCollectorConfig(path); err == nil {
		t.Fatal("native LNMP accepted with no target workers")
	}
	cfg.OperationWorkers = 1
	retirementFixtureJSON(t, path, cfg)
	got, err := readCollectorConfig(path)
	if err != nil || !got.managedOperations() {
		t.Fatalf("standalone native LNMP connector could not be configured: %v", err)
	}
	cfg.OperationJournal = ""
	retirementFixtureJSON(t, path, cfg)
	if _, err := readCollectorConfig(path); err == nil {
		t.Fatal("native LNMP accepted with no operation journal")
	}
}
