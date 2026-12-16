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
	sender := func(t *testing.T) func(string, string, string, any, int, any) {
		return func(method, path, actor string, value any, status int, out any) {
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
	}
	send := sender(t)
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin",
		localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send(http.MethodPut, editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	failure := time.Now().UTC().Add(-time.Minute)
	hash := strings.Repeat("a", 64)
	summary := delivery.PVCRecoveryPlan{
		Name: "files", Source: delivery.PVCFileClaim{ClusterUID: "cluster-1", Namespace: "site", Claim: "source", UID: "source-1"},
		Target:   delivery.PVCFileClaim{ClusterUID: "cluster-2", Namespace: "site", Claim: "target", UID: "target-2"},
		BackupID: "snapshot", NewDirectory: "restored", ManifestSHA256: hash, PayloadSHA256: hash, PayloadBytes: 2048,
		Sample: "proof.txt", SampleSHA256: hash, RecoveryPointAt: failure.Add(-time.Second), FailureAt: failure, MaxRPOMS: 2000, MaxRTOMS: 300000,
	}
	operations, claim := editConnector+"/operations", editConnector+"/operation-claim"
	for _, scenario := range []string{"objectives-met", "objectives-missed", "browser-preflight"} {
		t.Run(scenario, func(t *testing.T) {
			send := sender(t)
			current := summary
			id := scenario
			if scenario == "objectives-missed" {
				current.MaxRPOMS = 0
				current.NewDirectory = "second-drill"
			}
			if scenario == "browser-preflight" {
				id = "00000000-0000-4000-8000-000000000049"
				current.NewDirectory = "browser-drill"
				current = bindPVCFixtureGeneration(t, current)
				current.ArchiveVerified = true
			}
			raw, err := json.Marshal(current)
			if err != nil {
				t.Fatal(err)
			}
			fingerprint := sha256.Sum256(raw)
			plan := localruntime.OperationPlan{Kind: "site-pvc-recovery", Target: current.Name, Action: "restore",
				Resource: current.NewDirectory, Manifest: string(raw), SHA256: hex.EncodeToString(fingerprint[:]), ArtifactSHA256: hash}
			input := localruntime.OperationInput{ID: id, Plan: plan}
			tampered := input
			tampered.Plan.Resource = "different-dir"
			send(http.MethodPost, operations, "admin", tampered, 400, nil)
			var publish func(bool)
			if scenario == "browser-preflight" {
				publish = submitBrowserPVCRecovery(t, send, input, current.ConsoleTarget())
			} else {
				send(http.MethodPost, operations, "viewer", input, 403, nil)
				send(http.MethodPost, operations, "admin", input, 201, nil)
			}
			var work localruntime.OperationWork
			send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
			if work.Mode != "idle" {
				t.Fatal("unapproved PVC operation was claimed")
			}
			operation := operations + "/" + id
			if publish != nil {
				review := localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}
				send(http.MethodPut, operation+"/review", "admin", review, 403, nil)
				publish(false)
				send(http.MethodPut, operation+"/review", "reviewer", review, 409, nil)
				publish(true)
			}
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
			if publish != nil {
				publish(false)
				send(http.MethodPost, operation+"/authorize", "agent", authorization, 409, nil)
				publish(true)
			}
			send(http.MethodPost, operation+"/authorize", "agent", authorization, 200, nil)
			setApprovalDeadline(-1)
			send(http.MethodPost, operation+"/renew", "agent", authorization, 200, nil)
			if publish != nil {
				publish(false)
				send(http.MethodPost, operation+"/authorize", "agent", authorization, 409, nil)
				publish(true)
			}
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
			report.Format = 2
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
			report.Format, report.TreeSHA256 = 1, strings.Repeat("a", 64)
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
			if publish != nil {
				report.Format = 2
			} else {
				report.TreeSHA256 = ""
			}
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
			assertRecoveryLedgerMeasurement(t, func(path string, out any) {
				send(http.MethodGet, path, "viewer", nil, 200, out)
			}, saved.Plan.Kind, saved.ID, saved.Status, report.ObservedRPOMS, report.ObservedRTOMS, report.ReadBackAt, report.ObjectivesMet)
			send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, nil)
		})
	}
}

func submitBrowserPVCRecovery(t *testing.T, send func(string, string, string, any, int, any),
	input localruntime.OperationInput, target delivery.PVCRecoveryTarget,
) func(bool) {
	t.Helper()
	const route = editConnector + "/pvc-recovery"
	const claimURL = route + "-preflight-claim"
	const preflights = route + "-preflights"
	key := target.ConsoleKey()
	targets := map[string]delivery.PVCRecoveryTarget{key: target}
	publish := func(available bool) {
		t.Helper()
		body := targets
		if !available {
			body = map[string]delivery.PVCRecoveryTarget{}
		}
		send(http.MethodPost, claimURL, "agent", body, 200, nil)
	}
	send(http.MethodGet, route+"-targets", "viewer", nil, 403, nil)
	request := map[string]string{"id": input.ID, "profile": key, "generation": target.Generation}
	send(http.MethodPost, preflights, "admin", request, 409, nil)
	publish(true)
	var catalog map[string]delivery.PVCRecoveryTarget
	send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
	if len(catalog) != 1 || catalog[key] != target {
		t.Fatalf("unexpected recovery catalog: %+v", catalog)
	}
	send(http.MethodPost, preflights, "admin", request, 201, nil)
	var claim struct {
		Work  map[string]string `json:"work"`
		Lease string            `json:"lease"`
	}
	send(http.MethodPost, claimURL, "agent", targets, 200, &claim)
	if claim.Lease == "" || claim.Work["id"] != input.ID || claim.Work["profile"] != key || claim.Work["generation"] != target.Generation {
		t.Fatal("connector did not receive the exact preflight request")
	}
	receipt := preflights + "/" + input.ID + "/receipt"
	renew := preflights + "/" + input.ID + "/renew"
	send(http.MethodPost, renew, "admin", map[string]any{"lease": claim.Lease, "targets": targets}, 403, nil)
	send(http.MethodPost, renew, "agent", map[string]any{"lease": claim.Lease, "targets": targets}, 200, nil)
	unverified := input.Plan
	unverified.Manifest = strings.Replace(unverified.Manifest, `"archive_verified":true,`, "", 1)
	unverifiedHash := sha256.Sum256([]byte(unverified.Manifest))
	unverified.SHA256 = hex.EncodeToString(unverifiedHash[:])
	send(http.MethodPut, receipt, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": unverified}, 409, nil)
	tampered := input.Plan
	tampered.Manifest = strings.Replace(tampered.Manifest, target.Target.UID, "another-pvc", 1)
	fingerprint := sha256.Sum256([]byte(tampered.Manifest))
	tampered.SHA256 = hex.EncodeToString(fingerprint[:])
	send(http.MethodPut, receipt, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": tampered}, 400, nil)
	var altered delivery.PVCRecoveryPlan
	if err := json.Unmarshal([]byte(tampered.Manifest), &altered); err != nil {
		t.Fatal(err)
	}
	tampered.Manifest = workspaceJSON(t, bindPVCFixtureGeneration(t, altered))
	fingerprint = sha256.Sum256([]byte(tampered.Manifest))
	tampered.SHA256 = hex.EncodeToString(fingerprint[:])
	send(http.MethodPut, receipt, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": tampered}, 409, nil)
	send(http.MethodPut, receipt, "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": input.Plan}, 200, nil)
	var preflight localruntime.ConnectorPreflightState
	send(http.MethodGet, preflights+"/"+input.ID, "admin", nil, 200, &preflight)
	if preflight.Status != "ready" || preflight.Plan == nil || *preflight.Plan != input.Plan {
		t.Fatal("browser preview did not retain the leased recovery plan")
	}
	send(http.MethodPost, editConnector+"/operations", "admin", input, 400, nil)
	submitURL := preflights + "/" + input.ID + "/submit"
	submit := map[string]string{"sha256": input.Plan.SHA256}
	publish(false)
	send(http.MethodPost, submitURL, "admin", submit, 409, nil)
	publish(true)
	send(http.MethodPost, submitURL, "admin", submit, 201, nil)
	send(http.MethodPost, submitURL, "admin", submit, 201, nil)
	return publish
}

func bindPVCFixtureGeneration(t *testing.T, plan delivery.PVCRecoveryPlan) delivery.PVCRecoveryPlan {
	t.Helper()
	evidence := plan.ArchiveVerified
	plan.ArchiveVerified = false
	plan.CatalogGeneration = ""
	generation := sha256.Sum256([]byte("pvc-recovery-generation-v1\x00" + workspaceJSON(t, plan)))
	plan.CatalogGeneration = hex.EncodeToString(generation[:])
	plan.ArchiveVerified = evidence
	return plan
}
