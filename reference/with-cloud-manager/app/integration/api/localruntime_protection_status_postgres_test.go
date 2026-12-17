//go:build linux || darwin

package apitest

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceRepositoryAudit(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	f := prepareProtectionMonitor(t, actors["agent"])
	var cfg map[string]any
	if err := delivery.DecodeFile(f.connector, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["protection_statuses"] = []map[string]any{{"name": "nightly", "file": filepath.Join(f.directory, "status", "nightly.json"), "repository_audit": true}}
	if err := os.WriteFile(f.connector, []byte(workspaceJSON(t, cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	tick, err := delivery.RunProtectionTick(t.Context(), f.schedule, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pin := delivery.SnapshotRetentionPin{ID: "private-pin", ManifestSHA256: strings.Repeat("a", 64)}
	policy := delivery.SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 1, MaxBytes: 1 << 60, RetainDays: 7, RetainLast: 1, RequireVerifiedProtection: true, Protected: []delivery.SnapshotRetentionPin{pin}}
	path := filepath.Join(f.directory, "repo", ".snapshot-policy.json")
	for _, state := range []string{"blocked", "healthy", "failed"} {
		if state == "healthy" {
			policy.Protected = nil
		}
		if state == "failed" {
			policy.Version = 0
		}
		if err := os.WriteFile(path, []byte(workspaceJSON(t, policy)), 0600); err != nil {
			t.Fatal(err)
		}
		audit, err := delivery.RunProtectionAudit(t.Context(), f.schedule)
		if (err == nil) != (state == "healthy") || !audit.ValidFor("nightly") {
			t.Fatalf("检查状态不符 %+v %v", audit, err)
		}
		if state == "failed" {
			if audit.State != "failed" || audit.Usage != nil {
				t.Fatal("检查失败时沿用旧的检查结果")
			}
		} else if u := audit.Usage; u == nil || u.Published != tick.Snapshot.Bytes || u.MaxBytes != 1<<60 || u.MaxSnapshots != 1 || u.Snapshots != 1 || u.Protected != 1 || (u.Unresolved == 1) != (state == "blocked") {
			t.Fatalf("检查统计异常 %+v", u)
		}
		stop := watchWorkspaceEditFixture(t, server, f.connector)
		awaitLiveConnectorWorkflow(t, state, func() bool {
			var snapshot localruntime.Snapshot
			send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
			for _, item := range snapshot.Resources {
				if p := item.Protection; p != nil && p.Audit != nil && p.Audit.CheckedAt.Equal(audit.CheckedAt) {
					raw := workspaceJSON(t, item)
					if strings.Contains(raw, f.directory) || strings.Contains(raw, pin.ID) || strings.Contains(raw, pin.ManifestSHA256) || workspaceJSON(t, p.Audit) != workspaceJSON(t, audit) || p.Status != "complete" {
						t.Fatal("仓库检查泄露私有信息或影响了备份回执")
					}
					return true
				}
			}
			return false
		})
		stop()
	}
}

func TestAcceptanceLocalProtectionStatus(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	f := prepareProtectionMonitor(t, actors["agent"])
	observe := func(status, quota string) localruntime.ProtectionObservation {
		t.Helper()
		var found localruntime.ProtectionObservation
		awaitLiveConnectorWorkflow(t, "backup plan observation", func() bool {
			var snapshot localruntime.Snapshot
			send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
			for _, item := range snapshot.Resources {
				if item.Kind == "protection-schedule" && item.Name == "nightly" && item.Protection != nil && item.Protection.Status == status {
					if status == "capture_failed" && (item.Protection.Receipt == nil || item.Protection.Receipt.Current.QuotaLimit != quota) {
						continue
					}
					found = *item.Protection
					if strings.Contains(workspaceJSON(t, item), f.directory) {
						t.Fatal("connector exposed private status paths")
					}
					return true
				}
			}
			return false
		})
		return found
	}
	stop := watchWorkspaceEditFixture(t, server, f.connector)
	observe("waiting", "")
	stop()
	if _, err := delivery.RunProtectionTick(t.Context(), f.schedule, f.today.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	stop = watchWorkspaceEditFixture(t, server, f.connector)
	complete := observe("complete", "")
	if complete.Receipt == nil || complete.Receipt.LastSuccess == nil || complete.Receipt.LastSuccess.BackupID == "" {
		t.Fatalf("missing success evidence: %+v", complete)
	}
	stop()
	var schedule delivery.ProtectionSchedule
	if err := delivery.DecodeFile(f.schedule, &schedule); err != nil {
		t.Fatal(err)
	}
	abandoned := *complete.Receipt
	abandoned.Current = delivery.ProtectionAttempt{Slot: f.today, StartedAt: f.today, State: "running"}
	abandoned.NextDue = f.today.Add(24 * time.Hour)
	if err := os.WriteFile(schedule.StatusFile, []byte(workspaceJSON(t, abandoned)), 0600); err != nil {
		t.Fatal(err)
	}
	stop = watchWorkspaceEditFixture(t, server, f.connector)
	interrupted := observe("interrupted", "")
	if interrupted.Receipt == nil || interrupted.Receipt.LastSuccess == nil ||
		interrupted.Receipt.LastSuccess.BackupID != complete.Receipt.LastSuccess.BackupID {
		t.Fatalf("interruption discarded the prior backup: %+v", interrupted)
	}
	stop()
	policyPath := filepath.Join(f.directory, "repo", ".snapshot-policy.json")
	for _, tc := range []struct {
		policy delivery.SnapshotRepositoryPolicy
		want   string
	}{
		{delivery.SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 1}, "snapshot_count"},
		{delivery.SnapshotRepositoryPolicy{Version: 1, MaxBytes: 1}, "snapshot_bytes"},
	} {
		if err := os.WriteFile(policyPath, []byte(workspaceJSON(t, tc.policy)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := delivery.RunProtectionTick(t.Context(), f.schedule, f.today); err == nil {
			t.Fatal("超出配额后仍创建了备份")
		}
		stop = watchWorkspaceEditFixture(t, server, f.connector)
		failed := observe("capture_failed", tc.want)
		stop()
		if failed.Receipt == nil || failed.Receipt.Current.QuotaLimit != tc.want ||
			failed.Receipt.LastSuccess == nil || failed.Receipt.LastSuccess.BackupID != complete.Receipt.LastSuccess.BackupID {
			t.Fatalf("配额原因或上次成功回执不符：%+v", failed)
		}
	}
	if err := os.Remove(policyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.site, f.site+"-offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := delivery.RunProtectionTick(t.Context(), f.schedule, f.today); err == nil {
		t.Fatal("missing source unexpectedly backed up")
	}
	watchWorkspaceEditFixture(t, server, f.connector)
	failed := observe("capture_failed", "")
	if failed.Receipt == nil || failed.Receipt.Current.QuotaLimit != "" || failed.Receipt.LastSuccess == nil ||
		failed.Receipt.LastSuccess.BackupID != complete.Receipt.LastSuccess.BackupID {
		t.Fatalf("previous success was lost on failure: %+v", failed)
	}
	send("PUT", diagnosticsSite+"/observation", "viewer", `{"sequence":1000}`, 403, nil)
	send("PUT", diagnosticsSite+"/observation", "agent2", `{"sequence":1000}`, 403, nil)
}

func TestAcceptanceLocalProtectionStatusFirstRunDeadline(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(api)
	defer server.Close()
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	f := prepareProtectionMonitor(t, actors["agent"])
	var schedule delivery.ProtectionSchedule
	if err := delivery.DecodeFile(f.schedule, &schedule); err != nil {
		t.Fatal(err)
	}
	slot := f.today.Add(-20 * time.Minute)
	schedule.At = slot.Format("15:04")
	if err := os.WriteFile(f.schedule, []byte(workspaceJSON(t, schedule)), 0600); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"token_file": filepath.Join(f.directory, "token"), "protection_statuses": []map[string]string{{
		"name": schedule.Name, "file": schedule.StatusFile, "schedule_file": f.schedule, "active_at": slot.Format(time.RFC3339),
	}}}
	if err := os.WriteFile(f.connector, []byte(workspaceJSON(t, config)), 0600); err != nil {
		t.Fatal(err)
	}
	expect := func(state string, hasReceipt bool) {
		t.Helper()
		awaitLiveConnectorWorkflow(t, state, func() bool {
			var snapshot localruntime.Snapshot
			send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
			for _, item := range snapshot.Resources {
				if p := item.Protection; item.Name == "nightly" && p != nil && p.Status == state &&
					(p.Receipt != nil) == hasReceipt && p.ExpectedSlot.Equal(slot) && p.NextDue.Equal(slot.Add(24*time.Hour)) {
					return true
				}
			}
			return false
		})
	}
	stop := watchWorkspaceEditFixture(t, server, f.connector)
	expect("overdue", false)
	stop()
	if _, err := delivery.RunProtectionTick(t.Context(), f.schedule, time.Now()); err != nil {
		t.Fatal(err)
	}
	watchWorkspaceEditFixture(t, server, f.connector)
	expect("complete", true)
}

type protectionMonitorFixture struct {
	directory string
	site      string
	connector string
	schedule  string
	today     time.Time
}

func prepareProtectionMonitor(t *testing.T, token string) protectionMonitorFixture {
	t.Helper()
	dir := t.TempDir()
	site, repo, status := filepath.Join(dir, "site"), filepath.Join(dir, "repo"), filepath.Join(dir, "status")
	for _, path := range []string{site, repo, status} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("known site contents"), 0600); err != nil {
		t.Fatal(err)
	}
	writeJSON := func(name string, value any) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(workspaceJSON(t, value)), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	source := writeJSON("source.json", delivery.FilesBackupProfile{Name: "fixture", BackupID: "baseline", Root: site, Repository: repo})
	receipt := filepath.Join(status, "nightly.json")
	today := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Minute)
	schedule := writeJSON("schedule.json", delivery.ProtectionSchedule{Name: "nightly", At: today.Format("15:04"),
		Timezone: "UTC", Missed: "latest", Source: "website-files", SourceProfile: source, StatusFile: receipt})
	tokenPath := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	connector := writeJSON("connector.json", map[string]any{"token_file": tokenPath, "protection_statuses": []map[string]string{
		{"name": "nightly", "file": receipt},
	}})
	return protectionMonitorFixture{directory: dir, site: site, connector: connector, schedule: schedule, today: today}
}
