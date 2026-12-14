package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
)

func TestAcceptancePanelSnapshotRestore(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_PANEL_RESTORE") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_PANEL_RESTORE=1 for the panel recovery drill")
	}
	testPanelSnapshotRestore(t, "", false)
}

func TestAcceptanceScheduledPanelSnapshotRestore(t *testing.T) {
	rclone := os.Getenv("CLOUD_MANAGER_TEST_PANEL_SCHEDULE_RCLONE")
	if rclone == "" {
		t.Skip("set CLOUD_MANAGER_TEST_PANEL_SCHEDULE_RCLONE for the scheduled panel recovery drill")
	}
	if !filepath.IsAbs(rclone) {
		t.Fatal("CLOUD_MANAGER_TEST_PANEL_SCHEDULE_RCLONE must be an absolute path")
	}
	testPanelSnapshotRestore(t, rclone, true)
}

func TestAcceptancePanelSnapshotWithAdmissionArchive(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_PANEL_RESTORE") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_PANEL_RESTORE=1 for the panel and admission archive drill")
	}
	testPanelSnapshotRestore(t, "", true)
}

func testPanelSnapshotRestore(t *testing.T, rclone string, includeArchive bool) {
	t.Helper()
	cli := os.Getenv("CLOUD_MANAGER_TEST_SITE_DELIVERY")
	if !filepath.IsAbs(cli) {
		t.Fatal("set CLOUD_MANAGER_TEST_SITE_DELIVERY to an absolute site-delivery binary path")
	}
	pgDump, err := exec.LookPath("pg_dump")
	if err != nil {
		t.Fatal(err)
	}
	source, isolated, _ := newPITRClusters(t)
	primary := source.start(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), primary); err != nil {
		t.Fatal(err)
	}
	fixture := priorityRolloutTargets()[0].fixture()
	seedPowerDrillData(t, primary, fixture, "before-snapshot")
	checkPanelSnapshotAssets(t, primary, true)

	base := filepath.Join(t.TempDir(), "panel")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repository")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	serviceFile := filepath.Join(base, "source-service.conf")
	settingsFile := filepath.Join(base, "api.env")
	profileFile := filepath.Join(base, "profile.json")
	const setting = "CLOUD_MANAGER_LISTEN_ADDR=127.0.0.1:8096\n"
	for name, data := range map[string]string{
		serviceFile:  "[panel]\nhost=" + source.socket + "\nport=5432\nuser=postgres\nsslmode=disable\n",
		settingsFile: setting,
	} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	profile := delivery.PanelSnapshotProfile{Panel: "recovery-drill", BackupID: "baseline", Repository: repo,
		PostgresBin: filepath.Dir(pgDump), ServiceFile: serviceFile, Database: "postgres",
		Settings: map[string]string{"api-env": settingsFile}}
	var admissions *panelAdmissionDrill
	if includeArchive {
		profile.AdmissionArchiveDatabase = "postgres"
		admissions = preparePanelAdmissionDrill(t, cli, profileFile, profile, source.socket)
	}
	writePanelScheduleJSON(t, profileFile, profile)
	backupID := profile.BackupID
	if rclone == "" {
		pitrCommand(t, cli, "panel-backup", "-panel-backup-profile", profileFile)
	} else {
		repo, backupID = runScheduledPanelBackup(t, cli, rclone, base, profileFile, profile, settingsFile)
	}
	meta, err := os.ReadFile(filepath.Join(repo, backupID, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(meta)
	pitrExec(t, primary, "UPDATE cmp_inventory_objects SET external_id='after-snapshot' WHERE external_id='before-snapshot'")
	checkPanelSnapshotAssets(t, primary, false)
	if admissions != nil {
		admissions.record(t, 2)
	}

	destination := filepath.Join(base, "staged")
	stageArgs := []string{"panel-restore-stage", "-repository", repo, "-id", backupID, "-destination", destination, "-manifest-sha256"}
	cmd := exec.CommandContext(t.Context(), cli, append(stageArgs, strings.Repeat("0", 64))...)
	if output, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(output, []byte("does not match approval")) {
		t.Fatalf("unreviewed restore was not rejected: %v %s", err, output)
	}
	approvedArgs := append(stageArgs, hex.EncodeToString(digest[:]))
	rejectDamagedPanelSnapshot(t, cli, filepath.Join(repo, backupID, "payload"), approvedArgs)
	pitrCommand(t, cli, approvedArgs...)
	if body, err := os.ReadFile(filepath.Join(destination, "settings", "api-env")); err != nil || string(body) != setting {
		t.Fatalf("recovered settings mismatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "source-service.conf")); !os.IsNotExist(err) {
		t.Fatalf("source service configuration was unexpectedly staged: %v", err)
	}
	if err := exec.CommandContext(t.Context(), cli, approvedArgs...).Run(); err == nil {
		t.Fatal("existing restore directory was overwritten")
	}

	recovered := startPanelRestorePostgres(t, isolated)
	pitrCommand(t, "pg_restore", "--dbname", isolated.dsn(), "--no-password", "--single-transaction",
		"--no-owner", "--no-privileges", "--no-tablespaces", filepath.Join(destination, "panel.dump"))
	checkPanelSnapshotAssets(t, recovered, true)
	checkPanelSnapshotAssets(t, primary, false)
	if admissions != nil {
		admissions.verifyRestore(t, destination)
	} else if _, err := os.Stat(filepath.Join(destination, "admission-archive.dump")); !os.IsNotExist(err) {
		t.Fatalf("unexpected admission archive for legacy panel snapshot: %v", err)
	}
}

func rejectDamagedPanelSnapshot(t *testing.T, cli, payloadPath string, args []string) {
	t.Helper()
	payload, err := os.ReadFile(payloadPath)
	if err != nil || len(payload) == 0 {
		t.Fatalf("read panel payload: %v", err)
	}
	damaged := bytes.Clone(payload)
	damaged[len(damaged)/2] ^= 1
	if err := os.WriteFile(payloadPath, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), cli, args...)
	if output, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(output, []byte("checksum mismatch")) {
		t.Fatalf("damaged snapshot was not rejected: %v %s", err, output)
	}
	if err := os.WriteFile(payloadPath, payload, 0600); err != nil {
		t.Fatal(err)
	}
}

func startPanelRestorePostgres(t *testing.T, cluster pitrCluster) *sql.DB {
	t.Helper()
	pitrCommand(t, "initdb", "-D", cluster.data, "-U", "postgres", "--no-locale", "--auth-local=trust", "--auth-host=reject")
	cluster.configure(t, "\nlisten_addresses = ''\nmax_locks_per_transaction = 384\n"+
		"unix_socket_directories = "+pitrSetting(cluster.socket)+"\nunix_socket_permissions = 0700\n")
	return cluster.start(t)
}

func checkPanelSnapshotAssets(t *testing.T, db *sql.DB, before bool) {
	t.Helper()
	app := pitrAPI(t, db)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tenants/tenant/projects/project/assets", nil)
	req.Header.Set("Authorization", "Bearer "+pitrServiceToken)
	result := httptest.NewRecorder()
	app.ServeHTTP(result, req)
	body := result.Body.Bytes()
	if result.Code != http.StatusOK || bytes.Contains(body, []byte("before-snapshot")) != before ||
		bytes.Contains(body, []byte("after-snapshot")) == before {
		t.Fatalf("restore API inventory does not match point in time: %d %s", result.Code, body)
	}
}
