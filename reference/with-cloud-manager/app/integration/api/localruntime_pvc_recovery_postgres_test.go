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

func TestAcceptancePVCRecoveryApproval(t *testing.T) {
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
	failure := time.Now().UTC().Add(-time.Minute)
	hash := strings.Repeat("a", 64)
	summary := delivery.PVCRecoveryPlan{
		Name: "files", Source: delivery.PVCFileClaim{ClusterUID: "cluster-1", Namespace: "site", Claim: "source", UID: "source-1"},
		Target:   delivery.PVCFileClaim{ClusterUID: "cluster-2", Namespace: "site", Claim: "target", UID: "target-2"},
		BackupID: "snapshot", NewDirectory: "restored", ManifestSHA256: hash, PayloadSHA256: hash, PayloadBytes: 2048,
		Sample: "proof.txt", SampleSHA256: hash, RecoveryPointAt: failure.Add(-time.Second), FailureAt: failure, MaxRPOMS: 2000, MaxRTOMS: 300000,
	}
	operations, claim := editConnector+"/operations", editConnector+"/operation-claim"
	for _, id := range []string{"objectives-met", "objectives-missed"} {
		t.Run(id, func(t *testing.T) {
			current := summary
			if id == "objectives-missed" {
				current.MaxRPOMS = 0
				current.NewDirectory = "second-drill"
			}
			raw, err := json.Marshal(current)
			if err != nil {
				t.Fatal(err)
			}
			fingerprint := sha256.Sum256(raw)
			plan := localruntime.OperationPlan{Kind: "site-pvc-recovery", Target: current.Name, Action: "restore",
				Resource: current.NewDirectory, Manifest: string(raw), SHA256: hex.EncodeToString(fingerprint[:]), ArtifactSHA256: hash}
			input := localruntime.OperationInput{ID: id, Plan: plan}
			send(http.MethodPost, operations, "viewer", input, 403, nil)
			tampered := input
			tampered.Plan.Resource = "different-dir"
			send(http.MethodPost, operations, "admin", tampered, 400, nil)
			send(http.MethodPost, operations, "admin", input, 201, nil)
			var work localruntime.OperationWork
			send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
			if work.Mode != "idle" {
				t.Fatal("unapproved PVC operation was claimed")
			}
			operation := operations + "/" + id
			send(http.MethodPut, operation+"/review", "reviewer", localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}, 200, nil)
			send(http.MethodPost, claim, "agent", nil, 200, &work)
			if work.Mode != "idle" {
				t.Fatal("legacy worker acquired a PVC recovery")
			}
			send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
			if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != id || work.Operation.RunUntil == nil || work.Lease == "" {
				t.Fatalf("leased PVC recovery: %q", work.Mode)
			}
			authorization := map[string]string{"sha256": plan.SHA256, "lease": work.Lease}
			type receiptInput struct {
				localruntime.OperationReceipt
				Lease string `json:"lease"`
			}
			report, ok := current.Report(id, plan.SHA256, time.Now().UTC())
			if !ok {
				t.Fatal("expected valid recovery measurement")
			}
			receipt := receiptInput{OperationReceipt: localruntime.OperationReceipt{
				SHA256: plan.SHA256, Status: "succeeded", State: "restored", PVCRecovery: &report,
			}, Lease: work.Lease}
			if !report.ObjectivesMet {
				receipt.Status, receipt.State = "rejected", "recovery_objectives_missed"
			}
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
			setApprovalDeadline := func(offsetSeconds int) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET
					approved_until=clock_timestamp()+$2::int*interval '1 second'
					WHERE connector_id='site' AND operation_id=$1`, id, offsetSeconds); err != nil {
					t.Fatal(err)
				}
			}
			setApprovalDeadline(-1)
			send(http.MethodPost, operation+"/authorize", "agent", authorization, 409, nil)
			setApprovalDeadline(120)
			send(http.MethodPost, operation+"/authorize", "agent", authorization, 200, nil)
			setApprovalDeadline(-1)
			send(http.MethodPost, operation+"/renew", "agent", authorization, 200, nil)
			setReviewerRole := func(role string) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role=$1
					WHERE tenant_id='tenant' AND project_id='project' AND principal_id='reviewer'`, role); err != nil {
					t.Fatal(err)
				}
			}
			setReviewerRole("viewer")
			send(http.MethodPost, operation+"/authorize", "agent", authorization, 403, nil)
			setReviewerRole("approver")
			send(http.MethodPost, operation+"/authorize", "agent", authorization, 200, nil)
			report.TargetUID = "replacement"
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
			report.TargetUID = current.Target.UID
			report.ObservedRTOMS++
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
			report.ObservedRTOMS--
			var saved localruntime.Operation
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, &saved)
			if saved.Status != receipt.Status || saved.Receipt == nil || saved.Receipt.PVCRecovery == nil ||
				*saved.Receipt.PVCRecovery != report || saved.WriteAuthorizedAt == nil {
				t.Fatalf("PVC recovery evidence not persisted: %+v", saved.Receipt)
			}
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, nil)
		})
	}
}
