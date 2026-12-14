package cloudtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

const panelScheduleWebDAVPassword = "test-panel-schedule-password"

func runScheduledPanelBackup(t *testing.T, cli, rclone, base, profileFile string, profile delivery.PanelSnapshotProfile, settingsFile string) (string, string) {
	t.Helper()
	endpoint, config := startPanelScheduleWebDAV(t, rclone, base)
	writePanelScheduleWebDAV(t, rclone, endpoint, config, "incorrect-test-password")
	transferFile := filepath.Join(base, "transfer.json")
	transfer := delivery.SnapshotTransfer{Repository: profile.Repository,
		Rclone: rclone, Config: config, Remote: "encrypted", Backend: "webdav", Prefix: "panel-drill", RemoteRetention: true}
	writePanelScheduleJSON(t, transferFile, transfer)

	schedule := delivery.ProtectionSchedule{Name: "nightly", Timezone: "UTC", At: time.Now().UTC().Add(-6 * time.Hour).Format("15:04"),
		Missed: "latest", Source: "cloud-manager-panel", SourceProfile: profileFile, TransferProfile: transferFile}
	scheduleFile := filepath.Join(base, "schedule.json")
	writePanelScheduleJSON(t, scheduleFile, schedule)
	failed, err := panelProtectionCLI(t, cli, scheduleFile)
	if err == nil || failed.State != "created" || failed.Snapshot == nil || failed.Remote != nil {
		t.Fatalf("failed upload must keep the new local backup: %+v %v", failed, err)
	}
	id := failed.Snapshot.ID
	if failed.Slot == nil || id != "nightly-"+failed.Slot.Format("20060102") {
		t.Fatalf("unexpected daily backup ID: %+v", failed)
	}

	changed := profile
	changed.Database = "different_database"
	writePanelScheduleJSON(t, profileFile, changed)
	if tick, err := panelProtectionCLI(t, cli, scheduleFile); err == nil || tick.Snapshot != nil {
		t.Fatalf("existing backup from a different database was reused: %+v %v", tick, err)
	}
	if profile.AdmissionArchiveDatabase != "" {
		changed = profile
		changed.AdmissionArchiveDatabase = "other_archive"
		writePanelScheduleJSON(t, profileFile, changed)
		if tick, err := panelProtectionCLI(t, cli, scheduleFile); err == nil || tick.Snapshot != nil {
			t.Fatalf("existing backup from a different archive was reused: %+v %v", tick, err)
		}
	}
	if err := os.WriteFile(settingsFile, []byte("changed after backup\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed = profile
	changed.ServiceFile = filepath.Join(base, "not-readable-after-backup.conf")
	writePanelScheduleJSON(t, profileFile, changed)

	writePanelScheduleWebDAV(t, rclone, endpoint, config, panelScheduleWebDAVPassword)
	retried, err := panelProtectionCLI(t, cli, scheduleFile)
	if err != nil || retried.State != "reused" || retried.Snapshot == nil ||
		*retried.Snapshot != *failed.Snapshot || retried.Remote == nil || retried.Remote.ID != id {
		t.Fatalf("scheduled upload retry did not reuse the local backup: %+v %v", retried, err)
	}
	repeated, err := panelProtectionCLI(t, cli, scheduleFile)
	if err != nil || repeated.State != "reused" || repeated.Remote == nil || *repeated.Remote != *retried.Remote {
		t.Fatalf("same-slot retry changed the confirmed remote receipt: %+v %v", repeated, err)
	}

	fetched := filepath.Join(base, "fetched")
	if err := os.Mkdir(fetched, 0700); err != nil {
		t.Fatal(err)
	}
	transfer.Repository, transfer.BackupID = fetched, id
	writePanelScheduleJSON(t, transferFile, transfer)
	listing, err := exec.CommandContext(t.Context(), cli, "snapshot-remote-list", "-snapshot-transfer", transferFile).Output()
	if err != nil {
		t.Fatal(err)
	}
	var catalog delivery.RemoteSnapshotCatalog
	if err := json.Unmarshal(listing, &catalog); err != nil || len(catalog.Entries) != 1 ||
		catalog.Entries[0].ManifestSHA256 != retried.Remote.ManifestSHA256 ||
		catalog.Entries[0].AdmissionArchiveDatabase != profile.AdmissionArchiveDatabase {
		t.Fatalf("remote catalog lost the admission archive coverage: %+v, %v", catalog, err)
	}
	pitrCommand(t, cli, "snapshot-remote-verify", "-snapshot-transfer", transferFile, "-manifest-sha256", retried.Remote.ManifestSHA256)
	pitrCommand(t, cli, "snapshot-fetch", "-snapshot-transfer", transferFile, "-manifest-sha256", retried.Remote.ManifestSHA256)
	return fetched, id
}

func panelProtectionCLI(t *testing.T, cli, schedule string) (delivery.ProtectionTick, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, cli, "protection-tick", "-schedule", schedule).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("protection-tick failed: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	var tick delivery.ProtectionTick
	if decodeErr := json.Unmarshal(output, &tick); decodeErr != nil {
		t.Fatalf("read schedule result: %v, process error: %v", decodeErr, err)
	}
	return tick, err
}

func writePanelScheduleJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func startPanelScheduleWebDAV(t *testing.T, rclone, base string) (string, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	objects, config := filepath.Join(base, "objects"), filepath.Join(base, "rclone.conf")
	if err := os.Mkdir(objects, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, rclone, "serve", "webdav", objects, "--config", config,
		"--addr", address, "--user", "schedule", "--pass", panelScheduleWebDAVPassword)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := cmd.Wait(); err != nil && cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			t.Errorf("test WebDAV server exited: %v", err)
		}
	})
	endpoint := "http://" + address + "/"
	client := &http.Client{Timeout: time.Second}
	pitrWait(t, "test WebDAV authentication", func(ctx context.Context) (bool, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return false, err
		}
		response, err := client.Do(req)
		if err != nil {
			return false, err
		}
		return response.StatusCode == http.StatusUnauthorized, response.Body.Close()
	})
	return endpoint, config
}

func writePanelScheduleWebDAV(t *testing.T, rclone, endpoint, config, password string) {
	t.Helper()
	obscure := func(value string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), rclone, "obscure", value).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	body := fmt.Sprintf("[base]\ntype = webdav\nurl = %s\nvendor = other\nuser = schedule\npass = %s\n"+
		"[encrypted]\ntype = crypt\nremote = base:\npassword = %s\n", endpoint, obscure(password),
		obscure("test-panel-backup-encryption-password"))
	if err := os.WriteFile(config, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
