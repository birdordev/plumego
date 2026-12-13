package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyNativeLNMPRecovery(t *testing.T, root, private, passwordPath string, site delivery.NativeLNMPProfile,
	active, stale delivery.NativeLNMPReleaseBundle, binary func(string) delivery.NativeLNMPBinary,
) {
	t.Helper()
	ctx := t.Context()
	repository := filepath.Join(private, "recovery-repo")
	stage := filepath.Join(private, "recovered")
	if err := os.Mkdir(repository, 0700); err != nil {
		t.Fatal(err)
	}
	retirementFixtureJSON(t, filepath.Join(repository, ".snapshot-policy.json"),
		delivery.SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 6, RetainDays: 1, RetainLast: 1})
	profile := filepath.Join(private, "native-recovery.json")
	input := delivery.NativeLNMPRecoveryProfile{ID: "site-protected", Repository: repository,
		Release: active, Client: binary("/usr/bin/mysql"), Dump: binary("/usr/bin/mysqldump"), AdminPassword: passwordPath}
	retirementFixtureJSON(t, profile, input)
	options := filepath.Join(private, "recovery-test-admin.cnf")
	secret, err := os.ReadFile(passwordPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(options, []byte("[client]\nuser=root\npassword="+strconv.Quote(string(secret))+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source := "/run/plumego-lnmp-" + site.Name + "-mysql/mysql.sock"
	mysqlFixtureQuery(t, ctx, options, source, site.Database,
		"CREATE TABLE proof (id INT PRIMARY KEY, data VARBINARY(16)) ENGINE=InnoDB; INSERT INTO proof VALUES (7,0x0011FF); "+
			"CREATE VIEW proof_view AS SELECT id, HEX(data) AS payload FROM proof; "+
			"CREATE PROCEDURE proof_value() SELECT COUNT(*) FROM proof;")
	if _, err := delivery.RecordNativeLNMPRecoveryPoint(ctx, profile); err == nil {
		t.Fatal("native recovery accepted a writable MySQL instance")
	}
	mysqlFixtureQuery(t, ctx, options, source, site.Database, "SET GLOBAL super_read_only=ON")
	restoreWrites := true
	defer func() {
		if restoreWrites {
			mysqlFixtureQuery(t, ctx, options, source, site.Database, "SET GLOBAL super_read_only=OFF")
		}
	}()
	wrong := input
	wrong.Release = stale
	retirementFixtureJSON(t, profile, wrong)
	if _, err := delivery.RecordNativeLNMPRecoveryPoint(ctx, profile); err == nil {
		t.Fatal("native recovery accepted an inactive release")
	}
	retirementFixtureJSON(t, profile, input)
	cli := os.Getenv("CMP_TEST_NATIVE_LNMP_RECOVERY_CLI")
	var receipt delivery.SiteRecoveryReceipt
	if cli != "" {
		receipt = nativeRecoveryFixtureCLI(t, cli, "native-lnmp-recovery-record", "-site-recovery-profile", profile)
	} else {
		receipt, err = delivery.RecordNativeLNMPRecoveryPoint(ctx, profile)
		if err != nil {
			t.Fatal(err)
		}
	}
	point := receipt.Point
	if point.Version != 2 || point.NativeLNMP == nil || point.NativeLNMP.ReleaseSHA256 != active.SHA256 ||
		point.NativeLNMP.Name != site.Name || point.Database.Manifest.EngineID == "" || point.Database.Manifest.Database != site.Database {
		t.Fatal("recovery point is not bound to the active release and instance")
	}
	if _, err := delivery.VerifySiteRecoveryPoint(ctx, repository, input.ID, receipt.SHA256); err != nil {
		t.Fatal(err)
	}
	replay, err := delivery.RecordNativeLNMPRecoveryPoint(ctx, profile)
	if err != nil || replay.SHA256 != receipt.SHA256 {
		t.Fatalf("native recovery replay replaced the original receipt: %v", err)
	}
	other := input
	other.ID = "site-later"
	retirementFixtureJSON(t, profile, other)
	remainingPoint, err := delivery.RecordNativeLNMPRecoveryPoint(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(7 * 24 * time.Hour)
	retention, err := delivery.PlanSnapshotRetention(ctx, repository, cutoff)
	if err != nil || len(retention.Remove) != 0 || len(retention.Protected) != 6 {
		t.Fatalf("native recovery points did not pin both sets of artifacts: %+v %v", retention, err)
	}
	if cli != "" {
		staged := nativeRecoveryFixtureCLI(t, cli, "native-lnmp-recovery-stage", "-repository", repository,
			"-id", input.ID, "-manifest-sha256", receipt.SHA256, "-destination", stage)
		if staged.SHA256 != receipt.SHA256 {
			t.Fatal("CLI staging returned a different recovery point")
		}
	} else if _, err := delivery.StageNativeLNMPRecoveryPoint(ctx, repository, input.ID, receipt.SHA256, stage); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(stage, "website", "index.html"))
	if err != nil || string(content) != "v3" {
		t.Fatalf("website read-back did not contain the gated release: %v", err)
	}
	var stagedReceipt delivery.SiteRecoveryReceipt
	if err := delivery.DecodeFile(filepath.Join(stage, "recovery-receipt.json"), &stagedReceipt); err != nil || stagedReceipt.SHA256 != receipt.SHA256 {
		t.Fatalf("published recovery directory did not retain its receipt: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(stage, "configuration.json"))
	if err != nil {
		t.Fatal(err)
	}
	var archive struct {
		Profile delivery.NativeLNMPProfile `json:"profile"`
		Files   map[string]string          `json:"files"`
	}
	if err := json.Unmarshal(config, &archive); err != nil || archive.Profile.Version != "v3" ||
		!strings.Contains(archive.Files["nginx.conf"], "listen 127.0.0.1:18181") || strings.Contains(string(config), string(secret)) {
		t.Fatalf("native configuration artifact is incomplete or contains credentials: %v", err)
	}
	verifyNativeRecoverySQL(t, ctx, root, private, options, passwordPath, site, binary,
		filepath.Join(stage, "database.sql"), point.Database.Manifest.EngineID)

	restorePayload := tamperNativeRecoveryPayload(t, filepath.Join(repository, point.NativeLNMP.Configuration.Manifest.ID, "payload"))
	if _, err := delivery.VerifySiteRecoveryPoint(ctx, repository, input.ID, receipt.SHA256); err == nil {
		t.Fatal("corrupt native configuration passed recovery verification")
	}
	badDestination := filepath.Join(private, "corrupt")
	if _, err := delivery.StageNativeLNMPRecoveryPoint(ctx, repository, input.ID, receipt.SHA256, badDestination); err == nil {
		t.Fatal("corrupt native configuration reached a recovery directory")
	}
	if _, err := os.Lstat(badDestination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt staging published a partial destination: %v", err)
	}
	restorePayload()
	if _, err := delivery.RetireSiteRecoveryPoint(ctx, repository, input.ID, receipt.SHA256); err != nil {
		t.Fatal(err)
	}
	retention, err = delivery.PlanSnapshotRetention(ctx, repository, cutoff)
	if err != nil || len(retention.Remove) != 3 || len(retention.Protected) != 3 {
		t.Fatalf("retiring one native point must release only its three artifacts: %+v %v", retention, err)
	}
	if os.Getenv("CMP_TEST_NATIVE_LNMP_RETIREMENT") == "1" || os.Getenv("CMP_TEST_NATIVE_LNMP_RECLAIM") == "1" {
		caddy := os.Getenv("CMP_TEST_DELIVERY_CADDY")
		if caddy == "" {
			t.Fatal("CMP_TEST_NATIVE_LNMP_RETIREMENT requires CMP_TEST_DELIVERY_CADDY")
		}
		restoreWrites = false
		verifyNativeLNMPRetirement(t, private, caddy, site, active, stale, repository, remainingPoint)
	}
}

func nativeRecoveryFixtureCLI(t *testing.T, cli string, args ...string) delivery.SiteRecoveryReceipt {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), cli, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("native recovery CLI %s: %v", args[0], err)
	}
	var receipt delivery.SiteRecoveryReceipt
	if err := json.Unmarshal(out, &receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func mysqlFixtureQuery(t *testing.T, ctx context.Context, options, socket, database, sql string) string {
	t.Helper()
	cmd := mysqlFixtureClient(ctx, options, socket, database)
	cmd.Stdin = strings.NewReader(sql)
	result, err := cmd.Output()
	if err != nil {
		t.Fatalf("execute fixture MySQL statement: %v", err)
	}
	return strings.TrimSpace(string(result))
}

func mysqlFixtureClient(ctx context.Context, options, socket, database string) *exec.Cmd {
	return exec.CommandContext(ctx, "/usr/bin/mysql", "--defaults-file="+options, "--protocol=SOCKET", "--socket="+socket,
		"--batch", "--skip-column-names", "--binary-mode", "--database="+database)
}

func tamperNativeRecoveryPayload(t *testing.T, path string) func() {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		t.Fatalf("read native configuration payload: %v", err)
	}
	corrupt := append([]byte(nil), raw...)
	corrupt[len(corrupt)-1] ^= 0xff
	if err := os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func verifyNativeRecoverySQL(t *testing.T, ctx context.Context, root, private, options, passwordPath string, site delivery.NativeLNMPProfile,
	binary func(string) delivery.NativeLNMPBinary, payload, sourceUUID string,
) {
	t.Helper()
	target := site
	target.Name = "recovery-fixture"
	target.MySQLData = filepath.Join(root, "recovery-database")
	targetProfile, bootstrap := filepath.Join(private, "target-site.json"), filepath.Join(private, "target-bootstrap.json")
	retirementFixtureJSON(t, targetProfile, target)
	retirementFixtureJSON(t, bootstrap, delivery.NativeLNMPDatabaseBootstrap{
		Site: targetProfile, Client: binary("/usr/bin/mysql"), AdminPassword: passwordPath,
	})
	if _, err := delivery.InitializeNativeLNMPDatabase(ctx, bootstrap); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(target.MySQLData, "recovery.sock")
	instance, cancel := context.WithCancel(ctx)
	defer cancel()
	command := exec.CommandContext(instance, target.MySQL.Path, "--no-defaults", "--user="+target.MySQLUser,
		"--datadir="+target.MySQLData, "--tmpdir="+target.MySQLData, "--socket="+socket, "--skip-networking",
		"--skip-log-bin", "--mysqlx=OFF", "--event-scheduler=OFF",
		"--pid-file="+filepath.Join(target.MySQLData, "recovery.pid"))
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		var exit *exec.ExitError
		if err := command.Wait(); err != nil && !errors.As(err, &exit) {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for {
		probe := mysqlFixtureClient(ctx, options, socket, target.Database)
		probe.Stdin = strings.NewReader("SELECT 1")
		if err := probe.Run(); err == nil {
			break
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			t.Fatal("isolated recovery MySQL did not become ready")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if uuid := mysqlFixtureQuery(t, ctx, options, socket, target.Database, "SELECT @@GLOBAL.server_uuid"); uuid == "" || uuid == sourceUUID {
		t.Fatal("the recovery target reused the original MySQL instance")
	}
	file, err := os.Open(payload)
	if err != nil {
		t.Fatal(err)
	}
	restore := mysqlFixtureClient(ctx, options, socket, target.Database)
	restore.Stdin = io.LimitReader(file, 8<<20)
	if err := errors.Join(restore.Run(), file.Close()); err != nil {
		t.Fatalf("import native recovery dump into isolated MySQL: %v", err)
	}
	if actual := mysqlFixtureQuery(t, ctx, options, socket, target.Database, "SELECT * FROM proof_view; CALL proof_value()"); actual != "7\t0011FF\n1" {
		t.Fatalf("restored MySQL row, view, or routine did not match: %q", actual)
	}
}
