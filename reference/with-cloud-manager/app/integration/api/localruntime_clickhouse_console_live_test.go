package apitest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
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
	db, server, lostReceipt, send := startRecoveryConsoleAPI(t, operation+"/receipt")
	send.call(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	watchLocalRuntimeFixture(t, server, makeRecoveryAgentConfig(t, configField, profile, send.token), recoveryAgentOutput{t})
	key := target.ConsoleKey()
	awaitLiveConnectorWorkflow(t, "ClickHouse recovery catalog", func() bool {
		var catalog map[string]delivery.ClickHouseRecoveryTarget
		send.call(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
		return catalog[key] == target
	})
	request := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send.call(http.MethodPost, route+"-preflights", "viewer", request, 403, nil)
	if payload != "" {
		verifyCorruptRecoveryPreflight(t, send.call, request, corruptID, route, payload)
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
