package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceClickHouseRecovery(t *testing.T) {
	t.Parallel()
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
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		raw := ""
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, response.Code, status, response.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, response, out)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin",
		localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	hash := strings.Repeat("a", 64)
	failure := time.Now().UTC().Add(-time.Minute)
	for _, kind := range []string{"keeper", "restore"} {
		t.Run(kind, func(t *testing.T) {
			keeper := delivery.KeeperApproval{Name: "analytics", Database: "analytics", Table: "events", TopologySHA256: hash,
				RecoveryPointAt: failure.Add(-time.Second), FailureAt: failure, MaxRPOMS: 0, MaxRTOMS: 180000,
				Shards: []delivery.KeeperShardBinding{{Keeper: "default", Path: "/analytics/events", Endpoints: []string{"recovery-keeper:9181"},
					Rows: "64", Checksum: "18446744073709551615", Replicas: []delivery.KeeperReplicaBinding{
						{Replica: "a", ContainerID: hash}, {Replica: "b", ContainerID: strings.Repeat("b", 64)},
					}}},
			}
			restore := delivery.ClickHouseRestoreApproval{Name: "analytics", RecoveryPoint: "point", Source: "analytics.events", Destination: "recovered.events",
				WindowStart: failure.Add(-2 * time.Second), WindowEnd: failure.Add(-time.Second), FailureAt: failure,
				BindingSHA256: hash, ManifestSHA256: hash, MaxRPOMS: 0, MaxRTOMS: 180000,
				Shards: []delivery.ClickHouseRestoreSummary{
					{Mode: "full", Target: "aaaaaaaaaaaa", Artifact: "bbbbbbbbbbbb"},
					{Mode: "incremental", Target: "cccccccccccc", Artifact: "dddddddddddd"},
				},
			}
			var plan any = keeper
			resource := keeper.Table
			if kind == "restore" {
				plan, resource = restore, restore.Destination
			}
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(raw)
			fingerprint := hex.EncodeToString(digest[:])
			command := localruntime.OperationInput{ID: kind, Plan: localruntime.OperationPlan{
				Kind: "site-clickhouse-" + kind, Target: "analytics", Resource: resource, Action: "restore",
				Manifest: string(raw), SHA256: fingerprint, ArtifactSHA256: hash,
			}}
			list := editConnector + "/operations"
			item := list + "/" + command.ID
			claim := editConnector + "/operation-claim"
			send(http.MethodPost, list, "viewer", command, 403, nil)
			send(http.MethodPost, list, "admin", command, 201, nil)
			var work localruntime.OperationWork
			send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
			if work.Mode != "idle" {
				t.Fatal("unapproved Keeper recovery was claimed")
			}
			send(http.MethodPut, item+"/review", "reviewer", localruntime.OperationReview{SHA256: fingerprint, Action: "approve"}, 200, nil)
			send(http.MethodPost, claim, "agent", nil, 200, &work)
			if work.Mode != "idle" {
				t.Fatal("legacy worker acquired a Keeper recovery")
			}
			send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
			if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != command.ID || work.Operation.RunUntil == nil || work.Lease == "" {
				t.Fatalf("leased Keeper recovery: %q", work.Mode)
			}
			keeperReport, keeperOK := keeper.Evidence(command.ID, fingerprint, time.Now().UTC())
			restoreReport, restoreOK := restore.Evidence(command.ID, fingerprint, time.Now().UTC())
			if !keeperOK || !restoreOK || keeperReport.ObjectivesMet || restoreReport.ObjectivesMet {
				t.Fatal("expected valid unmet RPO evidence")
			}
			type receiptInput struct {
				localruntime.OperationReceipt
				Lease string `json:"lease"`
			}
			receipt := receiptInput{OperationReceipt: localruntime.OperationReceipt{
				SHA256: fingerprint, Status: "rejected", State: "recovery_objectives_missed",
			}, Lease: work.Lease}
			if kind == "keeper" {
				receipt.Keeper = &keeperReport
			} else {
				receipt.ClickHouseRestore = &restoreReport
			}
			send(http.MethodPut, item+"/receipt", "agent", receipt, 409, nil)
			authorization := map[string]string{"sha256": fingerprint, "lease": work.Lease}
			send(http.MethodPost, item+"/authorize", "agent", authorization, 200, nil)
			send(http.MethodPost, item+"/renew", "agent", authorization, 200, nil)
			keeperReport.Healthy, restoreReport.VerifiedShards = 1, 1
			send(http.MethodPut, item+"/receipt", "agent", receipt, 409, nil)
			keeperReport.Healthy, restoreReport.VerifiedShards = 2, 2
			keeperReport.TopologySHA, restoreReport.ManifestSHA256 = strings.Repeat("b", 64), strings.Repeat("b", 64)
			send(http.MethodPut, item+"/receipt", "agent", receipt, 409, nil)
			keeperReport.TopologySHA, restoreReport.ManifestSHA256 = hash, hash
			var saved localruntime.Operation
			send(http.MethodPut, item+"/receipt", "agent", receipt, 200, &saved)
			if saved.Receipt == nil {
				t.Fatal("recovery receipt not persisted")
			}
			if kind == "keeper" && (saved.Receipt.Keeper == nil || *saved.Receipt.Keeper != keeperReport) {
				t.Fatalf("Keeper evidence not persisted: %+v", saved.Receipt)
			}
			if kind == "restore" && (saved.Receipt.ClickHouseRestore == nil || *saved.Receipt.ClickHouseRestore != restoreReport) {
				t.Fatalf("ClickHouse restore evidence not persisted: %+v", saved.Receipt)
			}
			read := func(path string, out any) {
				send(http.MethodGet, path, "viewer", nil, 200, out)
			}
			if kind == "keeper" {
				assertRecoveryLedgerMeasurement(t, read, saved.Plan.Kind, saved.ID, saved.Status,
					keeperReport.ObservedRPOMS, keeperReport.ObservedRTOMS, keeperReport.ReadBackAt, keeperReport.ObjectivesMet)
			} else {
				assertRecoveryLedgerMeasurement(t, read, saved.Plan.Kind, saved.ID, saved.Status,
					restoreReport.ObservedRPOMS, restoreReport.ObservedRTOMS, restoreReport.ReadBackAt, restoreReport.ObjectivesMet)
			}
			send(http.MethodPut, item+"/receipt", "agent", receipt, 200, nil)
		})
	}
}
