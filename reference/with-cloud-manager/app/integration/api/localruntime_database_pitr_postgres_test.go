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

func TestAcceptanceDatabasePITR(t *testing.T) {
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
	operations, claim := editConnector+"/operations", editConnector+"/operation-claim"
	for _, engine := range []string{"postgres", "mysql"} {
		for _, outcome := range []string{"objectives-met", "objectives-missed"} {
			id := engine + "-" + outcome
			t.Run(id, func(t *testing.T) {
				plan, report := pitrFixture(t, engine, id, hash, failure, outcome == "objectives-met")
				input := localruntime.OperationInput{ID: id, Plan: plan}
				send(http.MethodPost, operations, "viewer", input, 403, nil)
				tampered := input
				tampered.Plan.Resource = "different-dir"
				send(http.MethodPost, operations, "admin", tampered, 400, nil)
				send(http.MethodPost, operations, "admin", input, 201, nil)
				var work localruntime.OperationWork
				send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
				if work.Mode != "idle" {
					t.Fatal("unapproved PITR operation was claimed")
				}
				operation := operations + "/" + id
				send(http.MethodPut, operation+"/review", "reviewer", localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}, 200, nil)
				send(http.MethodPost, claim, "agent", nil, 200, &work)
				if work.Mode != "idle" {
					t.Fatal("legacy worker acquired a PITR recovery")
				}
				send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
				if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != id || work.Operation.RunUntil == nil || work.Lease == "" {
					t.Fatalf("leased PITR recovery: %q", work.Mode)
				}
				authorization := map[string]string{"sha256": plan.SHA256, "lease": work.Lease}
				type receiptInput struct {
					localruntime.OperationReceipt
					Lease string `json:"lease"`
				}
				receipt := receiptInput{OperationReceipt: localruntime.OperationReceipt{
					SHA256: plan.SHA256, Status: "succeeded", State: "restored",
				}, Lease: work.Lease}
				if engine == "postgres" {
					receipt.PostgresPITR = &report
				} else {
					receipt.MySQLPITR = &report
				}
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
				report.SampleSHA256 = strings.Repeat("b", 64)
				send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
				report.SampleSHA256 = hash
				report.ObservedRTOMS++
				send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
				report.ObservedRTOMS--
				format := report.Format
				if engine == "postgres" && report.ObjectivesMet {
					format = 2
				}
				report.Format = 3
				send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
				if engine == "mysql" {
					report.Format = 2
					send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
				}
				report.Format = format
				var saved localruntime.Operation
				send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, &saved)
				if saved.Status != receipt.Status || saved.Receipt == nil || saved.WriteAuthorizedAt == nil {
					t.Fatalf("PITR evidence not persisted: %+v", saved.Receipt)
				}
				proof := saved.Receipt.PostgresPITR
				if engine == "mysql" {
					proof = saved.Receipt.MySQLPITR
				}
				if proof == nil || *proof != report {
					t.Fatalf("PITR evidence differs: %+v", proof)
				}
				send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, nil)
			})
		}
	}
}

func pitrFixture(t *testing.T, engine, id, hash string, failure time.Time, objectivesMet bool) (localruntime.OperationPlan, delivery.PITREvidence) {
	t.Helper()
	maxRPO := int64(2500)
	if !objectivesMet {
		maxRPO = 0
	}
	commit := failure.Add(-time.Second).Truncate(time.Second)
	postgres := delivery.PostgresPITRApproval{Name: "billing", Database: "billing", Target: id, BindingSHA256: hash,
		ManifestSHA256: hash, WALSHA256: hash, SampleSHA256: hash, RecoverUntil: commit, FailureAt: failure, MaxRPOMS: maxRPO, MaxRTOMS: 300000}
	mysql := delivery.MySQLPITRApproval{Name: "billing", Database: "billing", Target: id, BindingSHA256: hash,
		DumpSHA256: hash, LogsSHA256: hash, SampleSHA256: hash, StopLog: "binlog.000002", StopPosition: 503,
		LastCommitAt: commit, FailureAt: failure, MaxRPOMS: maxRPO, MaxRTOMS: 300000}
	var summary any = postgres
	if engine == "mysql" {
		summary = mysql
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(raw)
	plan := localruntime.OperationPlan{Kind: "site-" + engine + "-pitr", Target: "billing", Action: "restore",
		Resource: id, Manifest: string(raw), SHA256: hex.EncodeToString(fingerprint[:]), ArtifactSHA256: hash}
	now := time.Now().UTC()
	var report delivery.PITREvidence
	var ok bool
	if engine == "mysql" {
		report, ok = mysql.Evidence(id, plan.SHA256, hash, now)
	} else {
		report, ok = postgres.Evidence(id, plan.SHA256, hash, commit, now)
	}
	if !ok || report.ObjectivesMet != objectivesMet {
		t.Fatal("expected valid recovery measurement")
	}
	return plan, report
}
