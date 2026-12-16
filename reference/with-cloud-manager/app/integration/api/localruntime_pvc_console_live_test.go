package apitest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLivePVCRecoveryConsoleWorkflow(t *testing.T) {
	profile := os.Getenv("PLUMEGO_PVC_CONSOLE_PROFILE")
	if profile == "" {
		t.Skip("set PLUMEGO_PVC_CONSOLE_PROFILE inside a disposable k3s transfer pod")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("isolated PostgreSQL is required")
	}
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
	const id = "00000000-0000-4000-8000-000000000059"
	const route = editConnector + "/pvc-recovery"
	const item = route + "-preflights/" + id
	const operation = editConnector + "/operations/" + id
	var lostReceipt atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == operation+"/receipt" && lostReceipt.CompareAndSwap(false, true) {
			http.Error(w, "injected receipt transport failure", http.StatusServiceUnavailable)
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
			t.Fatalf("%s %s as %s: got %d, want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	target, err := delivery.DescribePVCRecoveryTarget(profile)
	if err != nil || target == nil {
		t.Fatalf("read opted-in target: %v", err)
	}
	var siteProfile delivery.PVCFileProfile
	fixturePath, err := filepath.EvalSymlinks(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.DecodeFile(fixturePath, &siteProfile); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(siteProfile.Mount, target.NewDirectory)
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	token, config, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte(tokens["agent"]), 0600); err != nil {
		t.Fatal(err)
	}
	raw := workspaceJSON(t, map[string]any{"token_file": token, "pvc_recovery_profiles": []string{profile},
		"operation_workers": 1, "operation_journal": journal})
	if err := os.WriteFile(config, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	watchWorkspaceEditFixture(t, server, config)

	key := target.ConsoleKey()
	awaitLiveConnectorWorkflow(t, "connector catalog", func() bool {
		var catalog map[string]delivery.PVCRecoveryTarget
		send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
		return catalog[key] == *target
	})
	request := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send(http.MethodPost, route+"-preflights", "admin", request, 201, nil)
	var preview localruntime.ConnectorPreflightState
	awaitLiveConnectorWorkflow(t, "mount and snapshot preflight", func() bool {
		send(http.MethodGet, item, "admin", nil, 200, &preview)
		if preview.Status == "unavailable" || preview.Status == "ineligible" {
			t.Fatalf("site refused recovery preflight: %s", preview.Status)
		}
		return preview.Status == "ready" && preview.Plan != nil
	})
	var verified delivery.PVCRecoveryPlan
	if err := json.Unmarshal([]byte(preview.Plan.Manifest), &verified); err != nil || !verified.ArchiveVerified {
		t.Fatalf("browser plan lacks archive verification: %v", err)
	}
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, 201, nil)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("destination changed before approval: %v", err)
	}
	review := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"}
	send(http.MethodPut, operation+"/review", "admin", review, 403, nil)
	send(http.MethodPut, operation+"/review", "reviewer", review, 200, nil)
	awaitLiveConnectorWorkflow(t, "lost write receipt", lostReceipt.Load)
	var onVolume delivery.PVCRecoveryReport
	if err := delivery.DecodeFile(filepath.Join(destination, "recovery-report.json"), &onVolume); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(siteProfile.Repository, siteProfile.BackupID)
	withdrawn := filepath.Join(siteProfile.Repository, ".withdrawn-"+siteProfile.BackupID)
	if err := os.Rename(archive, withdrawn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Rename(withdrawn, archive); err != nil {
			t.Error(err)
		}
	})
	if target, err := delivery.DescribePVCRecoveryTarget(profile); err == nil || target != nil {
		t.Fatalf("withdrawn archive is still available for new recovery: %+v %v", target, err)
	}
	if _, err := db.ExecContext(t.Context(),
		`UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	var restored localruntime.Operation
	awaitLiveConnectorWorkflow(t, "read-only receipt reconciliation without the source archive", func() bool {
		send(http.MethodGet, operation, "admin", nil, 200, &restored)
		return restored.Status == "succeeded"
	})
	if restored.Receipt == nil || restored.Receipt.PVCRecovery == nil || !onVolume.ObjectivesMet ||
		onVolume.Format != 2 || len(onVolume.TreeSHA256) != 64 || onVolume.TargetUID != target.Target.UID || *restored.Receipt.PVCRecovery != onVolume || restored.Plan != *preview.Plan {
		t.Fatalf("unexpected recovered receipt: %+v", restored.Receipt)
	}
	data, err := os.ReadFile(filepath.Join(destination, "data", siteProfile.Recovery.Sample))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != siteProfile.Recovery.SampleSHA256 {
		t.Fatalf("independent readback did not match the sample: %v", err)
	}
	unexpected, err := os.CreateTemp(filepath.Join(destination, "data"), "unexpected-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := unexpected.Close(); err != nil {
		t.Fatal(err)
	}
	if _, dispatched, err := delivery.ExecutePVCRecovery(t.Context(), profile, id, preview.Plan.SHA256, verified, false, nil); err == nil || dispatched {
		t.Fatal("read-only reconciliation accepted a new file outside the approved sample")
	}
	if err := os.Remove(unexpected.Name()); err != nil {
		t.Fatal(err)
	}
	recovered, dispatched, err := delivery.ExecutePVCRecovery(t.Context(), profile, id, preview.Plan.SHA256, verified, false, nil)
	if err != nil || dispatched || recovered != onVolume {
		t.Fatalf("reconciliation did not recover after removing the introduced file: %t %v", dispatched, err)
	}

}

func awaitLiveConnectorWorkflow(t *testing.T, phase string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(50 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", phase)
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-tick.C:
		}
	}
}
