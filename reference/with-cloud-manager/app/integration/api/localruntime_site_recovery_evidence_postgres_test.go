package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"os"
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

func TestAcceptanceSiteRecoveryEvidenceProtocol(t *testing.T) {
	t.Parallel()
	runSiteRecoveryEvidenceProtocol(t, nil, nil)
}

func TestAcceptanceNativeLNMPRecoveryEvidence(t *testing.T) {
	path := os.Getenv("CMP_TEST_NATIVE_RECOVERY_DRILL_PROOF")
	if path == "" {
		t.Skip("requires the isolated MySQL recovery drill proof")
	}
	var fixture struct {
		Plan   delivery.SiteRecoveryDrillPlan   `json:"plan"`
		Report delivery.SiteRecoveryDrillReport `json:"report"`
	}
	if err := delivery.DecodeFile(path, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Plan.Summary.Mode != delivery.NativeRecoveryDrillMode || !fixture.Report.ValidMeasurements() || !fixture.Report.ObjectivesMet {
		t.Fatal("native recovery proof did not contain measured recovery")
	}
	runSiteRecoveryEvidenceProtocol(t, &fixture.Plan, &fixture.Report)
}

func runSiteRecoveryEvidenceProtocol(t *testing.T, source *delivery.SiteRecoveryDrillPlan, evidence *delivery.SiteRecoveryDrillReport) {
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
	send := func(method, path, principal, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	hash := strings.Repeat("b", 64)
	failure := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
	summary := delivery.SiteRecoveryDrillSummary{PointID: "point", PointSHA256: hash, FailureAt: failure, MaxRPOMS: 1000, MaxRTOMS: 120000}
	plan := localruntime.OperationPlan{Kind: localruntime.SiteRecoveryDrillKind, Action: "restore", Target: "isolated",
		Version: "v1", SHA256: hash, BaselineSHA256: hash, ArtifactSHA256: hash}
	if source != nil {
		plan.Target, plan.Version, plan.SHA256 = source.Name, source.Version, source.SHA256
		plan.BaselineSHA256, plan.ArtifactSHA256 = source.BaselineSHA256, source.ArtifactSHA256
		summary = source.Summary
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	operations := editConnector + "/operations"
	claimPath := editConnector + "/operation-claim"
	plan.Manifest = string(raw)
	claim := func(id string) (string, map[string]string) {
		t.Helper()
		send("POST", operations, "admin", workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), 201, nil)
		opPath := operations + "/" + id
		send("PUT", opPath+"/review", "admin", workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}), 403, nil)
		send("PUT", opPath+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}), 200, nil)
		var work localruntime.OperationWork
		send("POST", claimPath, "agent", "", 200, &work)
		if work.Mode != "idle" || work.Operation != nil {
			t.Fatal("lease-free worker claimed a joint recovery")
		}
		send("POST", claimPath+"?mode=target", "agent", "", 200, &work)
		if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != id || work.Lease == "" {
			t.Fatal("target worker did not claim the recovery")
		}
		return opPath, map[string]string{"sha256": plan.SHA256, "lease": work.Lease}
	}

	readBack := time.Now().UTC().Truncate(time.Millisecond)
	report := delivery.SiteRecoveryDrillReport{Format: 1, OperationID: "report", PlanSHA256: plan.SHA256,
		PointID: summary.PointID, PointSHA256: summary.PointSHA256, Target: plan.Target, TargetVersion: plan.Version,
		DatabaseSHA256: hash, FileSampleSHA256: hash, RowSampleSHA256: hash,
		RecoveryPointAt: failure.Add(-time.Second), FailureAt: failure, ReadBackAt: readBack,
		ObservedRPOMS: 1000, ObservedRTOMS: readBack.Sub(failure).Milliseconds(), MaxRPOMS: 1000, MaxRTOMS: 120000, ObjectivesMet: true}
	if evidence != nil {
		report = *evidence
	}
	opPath, auth := claim(report.OperationID)
	type request struct {
		localruntime.OperationReceipt
		Lease string `json:"lease"`
	}
	post := func(value delivery.SiteRecoveryDrillReport, status int, out any) {
		t.Helper()
		body := request{OperationReceipt: localruntime.OperationReceipt{SHA256: plan.SHA256,
			Status: "succeeded", State: "restored", Recovery: &value}, Lease: auth["lease"]}
		send("PUT", opPath+"/receipt", "agent", workspaceJSON(t, body), status, out)
	}
	post(report, 409, nil)
	send("POST", opPath+"/authorize", "agent", workspaceJSON(t, auth), 200, nil)
	cases := []func(*delivery.SiteRecoveryDrillReport){
		func(r *delivery.SiteRecoveryDrillReport) { r.OperationID = "previous" },
		func(r *delivery.SiteRecoveryDrillReport) { r.PointSHA256 = strings.Repeat("c", 64) },
		func(r *delivery.SiteRecoveryDrillReport) { r.MaxRTOMS-- },
		func(r *delivery.SiteRecoveryDrillReport) { r.ObservedRPOMS-- },
		func(r *delivery.SiteRecoveryDrillReport) { r.ObjectivesMet = false },
		func(r *delivery.SiteRecoveryDrillReport) { r.DatabaseSHA256 = "/restricted/path" },
		func(r *delivery.SiteRecoveryDrillReport) {
			r.ReadBackAt = r.ReadBackAt.Add(2 * time.Minute)
			r.ObservedRTOMS += 120_000
		},
	}
	for _, change := range cases {
		invalid := report
		change(&invalid)
		post(invalid, 409, nil)
	}
	var saved localruntime.Operation
	post(report, 200, &saved)
	if saved.Receipt == nil || saved.Receipt.Recovery == nil || *saved.Receipt.Recovery != report {
		t.Fatalf("stored recovery evidence differs: %+v", saved.Receipt)
	}
	assertRecoveryLedgerMeasurement(t, func(path string, out any) {
		send("GET", path, "viewer", "", 200, out)
	}, plan.Kind, saved.ID, saved.Status, report.ObservedRPOMS, report.ObservedRTOMS, report.ReadBackAt, report.ObjectivesMet)
	retry := report
	local := time.FixedZone("UTC+01", 3600)
	retry.ReadBackAt = retry.ReadBackAt.In(local)
	retry.FailureAt = retry.FailureAt.In(local)
	retry.RecoveryPointAt = retry.RecoveryPointAt.In(local)
	post(retry, 200, nil)
	replacement := report
	replacement.FileSampleSHA256 = strings.Repeat("c", 64)
	post(replacement, 409, nil)
	send("GET", opPath, "viewer", "", 200, &saved)
	if saved.Receipt == nil || saved.Receipt.Recovery == nil || *saved.Receipt.Recovery != report {
		t.Fatal("project viewer did not receive the immutable evidence")
	}

	legacyPath, legacyAuth := claim("legacy")
	send("POST", legacyPath+"/authorize", "agent", workspaceJSON(t, legacyAuth), 200, nil)
	legacyStatus := 200
	if source != nil {
		legacyStatus = 409
	}
	send("PUT", legacyPath+"/receipt", "agent", workspaceJSON(t, request{
		OperationReceipt: localruntime.OperationReceipt{SHA256: plan.SHA256, Status: "succeeded", State: "restored"}, Lease: legacyAuth["lease"],
	}), legacyStatus, nil)
	var legacy localruntime.Operation
	send("GET", legacyPath, "viewer", "", 200, &legacy)
	if source != nil {
		if legacy.Status == "succeeded" || legacy.Receipt != nil {
			t.Fatal("native drill settled without measured evidence")
		}
		return
	}
	if legacy.Receipt == nil || legacy.Receipt.Recovery != nil {
		t.Fatal("legacy receipt did not retain the original outcome")
	}
}
