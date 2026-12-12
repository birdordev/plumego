package apitest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveClickHouseConsoleWorkflow(t *testing.T) {
	backup := os.Getenv("PLUMEGO_CLICKHOUSE_CONSOLE_BACKUP")
	keeper := os.Getenv("PLUMEGO_CLICKHOUSE_CONSOLE_KEEPER")
	if backup == "" && keeper == "" {
		t.Skip("set profiles for disposable ClickHouse console recovery targets")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("isolated PostgreSQL is required for ClickHouse control-plane tests")
	}
	for _, tc := range []struct {
		name, profile, configField, kind string
		describe                         func(string) (*delivery.ClickHouseRecoveryTarget, error)
	}{
		{"mixed-shards", backup, "clickhouse_restore_profiles", "site-clickhouse-restore", delivery.DescribeClickHouseRestore},
		{"keeper", keeper, "clickhouse_keeper_approvals", "site-clickhouse-keeper", delivery.DescribeClickHouseKeeper},
	} {
		if tc.profile == "" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			target, err := tc.describe(tc.profile)
			if err != nil || target == nil {
				t.Fatalf("enrolled profile: %v", err)
			}
			reportDir, payload, restart := liveClickHouseConsolePaths(t, target.Mode, tc.profile)
			verifyLiveClickHouseConsole(t, *target, tc.profile, tc.configField, tc.kind, reportDir, payload, restart)
		})
	}
}

func liveClickHouseConsolePaths(t *testing.T, mode, profile string) (directory, payload string, restart bool) {
	t.Helper()
	if mode == delivery.ClickHouseKeeperRecovery {
		var p delivery.KeeperApprovalProfile
		if err := delivery.DecodeFile(profile, &p); err != nil {
			t.Fatal(err)
		}
		return p.ReportDirectory, "", p.RestartReadOnlyReplicas
	}
	var p delivery.ClickHouseRestoreProfile
	if err := delivery.DecodeFile(profile, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 2 || p.Shards[0].Mode != "full" || p.Shards[1].Mode != "incremental" {
		t.Fatal("the live test requires a full shard and an incremental shard")
	}
	shard := p.Shards[1]
	return p.ReportDirectory, filepath.Join(shard.Repository, shard.BackupID, "payload"), false
}

func verifyLiveClickHouseConsole(t *testing.T, target delivery.ClickHouseRecoveryTarget, profile, configField, kind, reportDir, payload string, restart bool) {
	t.Helper()
	const (
		id        = "00000000-0000-4000-8000-000000000094"
		corruptID = "00000000-0000-4000-8000-000000000095"
		route     = editConnector + "/clickhouse"
		item      = route + "-preflights/" + id
		operation = editConnector + "/operations/" + id
	)
	db, server, lostReceipt, send := startClickHouseConsoleAPI(t, operation+"/receipt")
	send.call(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	watchLocalRuntimeFixture(t, server, makeClickHouseAgentConfig(t, configField, profile, send.token), clickHouseAgentOutput{t})
	key := target.ConsoleKey()
	awaitLiveConnectorWorkflow(t, "ClickHouse recovery catalog", func() bool {
		var catalog map[string]delivery.ClickHouseRecoveryTarget
		send.call(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
		return catalog[key] == target
	})
	request := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send.call(http.MethodPost, route+"-preflights", "viewer", request, 403, nil)
	if payload != "" {
		verifyCorruptClickHousePreflight(t, send.call, request, corruptID, route, payload)
	}
	send.call(http.MethodPost, route+"-preflights", "admin", request, 201, nil)
	var preview localruntime.ConnectorPreflightState
	awaitLiveConnectorWorkflow(t, "ClickHouse preflight", func() bool {
		send.call(http.MethodGet, item, "admin", nil, 200, &preview)
		if preview.Status == "unavailable" || preview.Status == "ineligible" {
			t.Fatalf("ClickHouse preflight failed: %s", preview.Status)
		}
		return preview.Status == "ready" && preview.Plan != nil
	})
	if preview.Plan.Kind != kind || !strings.Contains(preview.Plan.Manifest, target.Generation) {
		t.Fatalf("preview is not bound to the enrolled %s target", kind)
	}
	if target.Mode == delivery.ClickHouseKeeperRecovery {
		var keeper delivery.KeeperApproval
		if err := json.Unmarshal([]byte(preview.Plan.Manifest), &keeper); err != nil {
			t.Fatal(err)
		}
		if keeper.RestartReadOnlyReplicas != restart {
			t.Fatal("Keeper preview changed the approved replica restart mode")
		}
	}
	send.call(http.MethodPost, editConnector+"/operations", "admin", localruntime.OperationInput{ID: id, Plan: *preview.Plan}, 400, nil)
	send.call(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": strings.Repeat("f", 64)}, 409, nil)
	send.call(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, 201, nil)
	report := filepath.Join(reportDir, id+"-"+preview.Plan.SHA256[:12]+".json")
	if _, err := os.Lstat(report); !os.IsNotExist(err) {
		t.Fatalf("operation receipt exists before approval: %v", err)
	}
	review := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"}
	send.call(http.MethodPut, operation+"/review", "admin", review, 403, nil)
	send.call(http.MethodPut, operation+"/review", "reviewer", review, 200, nil)
	awaitLiveConnectorWorkflow(t, "lost ClickHouse execution receipt", func() bool {
		var op localruntime.Operation
		send.call(http.MethodGet, operation, "admin", nil, 200, &op)
		if op.Status == "uncertain" || op.Status == "failed" || op.Status == "rejected" {
			t.Fatalf("recovery did not produce a successful receipt: %+v", op.Receipt)
		}
		return lostReceipt.Load()
	})
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	var restored localruntime.Operation
	awaitLiveConnectorWorkflow(t, "ClickHouse read-only receipt reconciliation", func() bool {
		send.call(http.MethodGet, operation, "admin", nil, 200, &restored)
		return restored.Status == "succeeded"
	})
	if restored.Receipt == nil || restored.Plan != *preview.Plan {
		t.Fatal("the original ClickHouse recovery plan or receipt was lost")
	}
	checkClickHouseConsoleEvidence(t, target.Mode, report, restored.Receipt)
}

type clickHouseAgentOutput struct{ t *testing.T }

func (w clickHouseAgentOutput) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

type clickHouseConsoleRequest func(method, path, actor string, value any, status int, out any)

type clickHouseConsoleClient struct {
	token string
	call  clickHouseConsoleRequest
}

func startClickHouseConsoleAPI(t *testing.T, receiptRoute string) (*sql.DB, *httptest.Server, *atomic.Bool, clickHouseConsoleClient) {
	t.Helper()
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
	var lostReceipt atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == receiptRoute && !lostReceipt.Load() {
			if r.Body == nil {
				t.Error("operation receipt body is missing")
				http.Error(w, "missing receipt", http.StatusBadRequest)
				return
			}
			var receipt localruntime.OperationReceipt
			raw, err := io.ReadAll(r.Body)
			if err != nil || json.Unmarshal(raw, &receipt) != nil {
				t.Error("operation receipt could not be decoded")
				http.Error(w, "invalid receipt", http.StatusBadRequest)
				return
			}
			if receipt.State == "restored" && lostReceipt.CompareAndSwap(false, true) {
				http.Error(w, "injected transport failure", http.StatusServiceUnavailable)
				return
			}
			t.Logf("site receipt status %s, state %s", receipt.Status, receipt.State)
			r.Body = io.NopCloser(bytes.NewReader(raw))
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
	return db, server, &lostReceipt, clickHouseConsoleClient{token: tokens["agent"], call: send}
}

func makeClickHouseAgentConfig(t *testing.T, field, profile, credential string) string {
	t.Helper()
	root := t.TempDir()
	token, cfg, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte(credential), 0600); err != nil {
		t.Fatal(err)
	}
	raw := workspaceJSON(t, map[string]any{"token_file": token, field: []string{profile},
		"operation_workers": 1, "operation_journal": journal})
	if err := os.WriteFile(cfg, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func verifyCorruptClickHousePreflight(t *testing.T, send clickHouseConsoleRequest, request map[string]string, id, route, payload string) {
	t.Helper()
	f, err := os.OpenFile(payload, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	var before [1]byte
	if _, err := f.ReadAt(before[:], 0); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.WriteAt(before[:], 0); err != nil {
			t.Error(err)
		}
	}()
	if _, err := f.WriteAt([]byte{before[0] ^ 0xff}, 0); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, route+"-preflights", "admin",
		map[string]string{"id": id, "profile": request["profile"], "generation": request["generation"]}, 201, nil)
	awaitLiveConnectorWorkflow(t, "corrupt incremental artifact rejection", func() bool {
		var preview localruntime.ConnectorPreflightState
		send(http.MethodGet, route+"-preflights/"+id, "admin", nil, 200, &preview)
		if preview.Status == "ready" || preview.Plan != nil {
			t.Fatalf("corrupt incremental shard produced an approval plan: %+v", preview)
		}
		return preview.Status == "unavailable"
	})
}

func checkClickHouseConsoleEvidence(t *testing.T, mode, path string, receipt *localruntime.OperationReceipt) {
	t.Helper()
	if mode == delivery.ClickHouseKeeperRecovery {
		var disk delivery.KeeperEvidence
		if err := delivery.DecodeFile(path, &disk); err != nil {
			t.Fatal(err)
		}
		if receipt.Keeper == nil || *receipt.Keeper != disk || !disk.ObjectivesMet || disk.Healthy < 2 {
			t.Fatalf("unexpected Keeper evidence: %+v", receipt.Keeper)
		}
		return
	}
	var disk delivery.ClickHouseRestoreEvidence
	if err := delivery.DecodeFile(path, &disk); err != nil {
		t.Fatal(err)
	}
	if receipt.ClickHouseRestore == nil || *receipt.ClickHouseRestore != disk || !disk.ObjectivesMet || disk.VerifiedShards != 2 {
		t.Fatalf("unexpected shard evidence: %+v", receipt.ClickHouseRestore)
	}
}
