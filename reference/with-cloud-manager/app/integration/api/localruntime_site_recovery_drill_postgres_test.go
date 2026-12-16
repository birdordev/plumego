//go:build linux || darwin

package apitest

import (
	"errors"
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
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

type siteRecoveryDrillFixture struct {
	Profile       string `json:"profile"`
	Plan          string `json:"plan"`
	ObjectivesMet bool   `json:"objectives_met"`
	BlockFiles    bool   `json:"block_files,omitempty"`
	loseReceipt   bool
}

func TestAcceptanceSiteRecoveryDrill(t *testing.T) {
	path := os.Getenv("CMP_TEST_SITE_RECOVERY_FIXTURES")
	if path == "" {
		t.Skip("requires isolated website and database recovery targets")
	}
	var fixtures map[string]siteRecoveryDrillFixture
	if err := delivery.DecodeFile(path, &fixtures); err != nil || len(fixtures) != 2 {
		t.Fatalf("expected PostgreSQL and MySQL fixtures: %v", err)
	}
	for _, engine := range []string{"postgresql", "mysql"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			runSiteRecoveryDrillAcceptance(t, fixtures[engine])
		})
	}
}

func TestAcceptanceSiteRecoveryConsole(t *testing.T) {
	fixturePath := os.Getenv("CMP_TEST_SITE_RECOVERY_CONSOLE_FIXTURE")
	if fixturePath == "" {
		socket := os.Getenv("CMP_TEST_SITE_RECOVERY_COMPOSE_SOCKET")
		if socket == "" {
			t.Skip("requires an enrolled isolated target or a disposable Compose environment")
		}
		for _, scenario := range []string{"publish-after-approval", "lost-receipt"} {
			t.Run(scenario, func(t *testing.T) {
				runSiteRecoveryDrillAcceptance(t, composeRecoveryFixture(t, socket, scenario == "publish-after-approval"))
			})
		}
		return
	}
	var fixture siteRecoveryDrillFixture
	if err := delivery.DecodeFile(fixturePath, &fixture); err != nil {
		t.Fatal(err)
	}
	runSiteRecoveryDrillAcceptance(t, fixture)
}

func runSiteRecoveryDrillAcceptance(t *testing.T, fixture siteRecoveryDrillFixture) {
	t.Helper()
	ctx := t.Context()
	var profile delivery.SiteRecoveryDrillProfile
	var input localruntime.OperationInput
	if err := delivery.DecodeFile(fixture.Profile, &profile); err != nil {
		t.Fatal(err)
	}
	if err := delivery.DecodeFile(fixture.Plan, &input); err != nil {
		t.Fatal(err)
	}
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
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
	var authorizations atomic.Int64
	var dropped atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fixture.loseReceipt && r.Method == http.MethodPut && r.URL.Path == editConnector+"/operations/"+input.ID+"/receipt" && dropped.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/authorize") && authorizations.Add(1) == 2 && fixture.BlockFiles {
			w.WriteHeader(http.StatusConflict)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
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
	fixtureRoot := t.TempDir()
	journal := filepath.Join(fixtureRoot, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(fixtureRoot, "token")
	if err := os.WriteFile(token, []byte(tokens["agent"]), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(fixtureRoot, "agent.json")
	if err := os.WriteFile(config, []byte(workspaceJSON(t, map[string]any{
		"token_file": token, "operation_journal": journal, "operation_workers": 1, "site_recovery_drills": []string{fixture.Profile},
	})), 0600); err != nil {
		t.Fatal(err)
	}
	stop := watchWorkspaceEditFixture(t, server, config)
	operations := editConnector + "/operations"
	opPath := operations + "/" + input.ID
	body := workspaceJSON(t, input)
	if profile.ConsoleRecovery {
		send("POST", operations, "admin", body, 400, nil)
		requestSiteRecoveryInConsole(t, profile, fixture.Profile, input, send)
	} else {
		send("POST", operations, "viewer", body, 403, nil)
		send("POST", operations, "admin", body, 201, nil)
	}
	send("PUT", opPath+"/receipt", "agent", workspaceJSON(t, localruntime.OperationReceipt{
		SHA256: input.Plan.SHA256, Status: "succeeded", State: "restored",
	}), 409, nil)
	send("PUT", opPath+"/receipt", "agent", workspaceJSON(t, localruntime.OperationReceipt{
		SHA256: input.Plan.SHA256, Status: "uncertain", State: "recovery_files_pending",
	}), 409, nil)
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: input.Plan.SHA256})
	resume := workspaceJSON(t, localruntime.OperationReview{Action: "publish-recovery-files", SHA256: input.Plan.SHA256})
	send("PUT", opPath+"/review", "admin", review, 403, nil)
	send("PUT", opPath+"/review", "reviewer", resume, 409, nil)
	if _, err := os.Stat(profile.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unapproved destination was published")
	}
	if _, err := delivery.PlanSiteRecoveryDrill(ctx, fixture.Profile); err != nil {
		t.Fatalf("database was mutated before independent approval: %v", err)
	}
	send("PUT", opPath+"/review", "reviewer", review, 200, nil)
	checkReconciliation := func(expected bool) {
		t.Helper()
		var page recoveryLedgerTestPage
		send("GET", recoveryLedgerPath+"?connector=site&kind=site-recovery-drill&outcome=reconciliation", "viewer", "", 200, &page)
		if !expected && len(page.Items) == 0 {
			return
		}
		if !expected || len(page.Items) != 1 || page.Items[0].ID != input.ID || !page.Items[0].Reconciliation || page.Items[0].Measurement != nil {
			t.Fatal("reconciliation filter disagrees with the recovery phase")
		}
	}
	var sealed *delivery.SiteRecoveryDrillReport
	if fixture.loseReceipt {
		awaitLiveConnectorWorkflow(t, "lost joint recovery receipt", dropped.Load)
		stop()
		var pending localruntime.Operation
		send("GET", opPath, "viewer", "", 200, &pending)
		if pending.Receipt != nil || pending.WriteAuthorizedAt == nil || pending.Status != "claimed" {
			t.Fatal("injected loss did not preserve the outstanding authorized operation")
		}
		before, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID, input.Plan.SHA256)
		if err != nil || before.ObjectivesMet != fixture.ObjectivesMet {
			t.Fatalf("missing sealed recovery before reconciliation: %v", err)
		}
		sealed = &before
		checkReconciliation(false)
		gates := authorizations.Load()
		if gates == 0 {
			t.Fatal("no write authorization observed")
		}
		setSiteRecoveryEnrollment(t, fixture.Profile, profile, false)
		diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
 WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, input.ID)
		checkReconciliation(true)
		t.Cleanup(func() {
			if authorizations.Load() != gates {
				t.Error("reconciliation requested another write authorization")
			}
		})
		watchLocalRuntimeFixture(t, server, config, recoveryAgentOutput{t})
		t.Logf("sealed joint recovery before restart: RPO %d ms, RTO %d ms", before.ObservedRPOMS, before.ObservedRTOMS)
	}
	var op localruntime.Operation
	for until := time.Now().Add(45 * time.Second); time.Now().Before(until); {
		send("GET", opPath, "admin", "", 200, &op)
		if op.Receipt != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if fixture.BlockFiles {
		stop()
		if op.Status != "uncertain" || op.Receipt == nil || op.Receipt.State != "unverified" ||
			op.WriteAuthorizedAt == nil || authorizations.Load() != 2 {
			t.Fatalf("expected a database dispatch followed by a blocked publication: %+v", op)
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
			WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, input.ID); err != nil {
			t.Fatal(err)
		}
		checkReconciliation(true)
		stopObserver := watchWorkspaceEditFixture(t, server, config)
		verifyUnpublishedSiteRecovery(t, fixture, profile, input, send)
		stopObserver()
		checkReconciliation(false)
		if authorizations.Load() != 2 {
			t.Fatal("the restarted observer attempted another write authorization")
		}
		send("PUT", opPath+"/review", "admin", resume, 403, nil)
		send("PUT", opPath+"/review", "viewer", resume, 403, nil)
		send("PUT", opPath+"/review", "reviewer", resume, 200, &op)
		if op.Status != "approved" || op.Receipt == nil || op.Receipt.State != "recovery_files_pending" {
			t.Fatalf("publication approval discarded its database evidence: %+v", op)
		}
		send("PUT", opPath+"/review", "reviewer", resume, 200, nil)
		if _, err := os.Lstat(profile.Destination); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("approval published the files without a site worker: %v", err)
		}
		watchWorkspaceEditFixture(t, server, config)
		awaitLiveConnectorWorkflow(t, "approved file publication", func() bool {
			send("GET", opPath, "admin", "", 200, &op)
			return op.Status == "succeeded" || op.Status == "rejected"
		})
		if authorizations.Load() != 4 {
			t.Fatalf("expected two publication authorization checks, got %d total", authorizations.Load())
		}
		var databaseWrites, publications int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE action='local_operation_write_authorized'),
			count(*) FILTER (WHERE action='local_operation_recovery_files_authorized') FROM cmp_project_audit
			WHERE tenant_id='tenant' AND project_id='project' AND local_connector_id='site' AND subject_id=$1`, input.ID).
			Scan(&databaseWrites, &publications); err != nil || databaseWrites != 1 || publications != 2 {
			t.Fatalf("incorrect recovery dispatch audit: database=%d files=%d err=%v", databaseWrites, publications, err)
		}
	}
	state, status := "restored", "succeeded"
	if !fixture.ObjectivesMet {
		state, status = "recovery_objectives_missed", "rejected"
	}
	if op.Status != status || op.Receipt == nil || op.Receipt.State != state || op.WriteAuthorizedAt == nil {
		t.Fatalf("site recovery did not finish with the expected evidence: %+v", op)
	}
	checkReconciliation(false)
	if !profile.ProtectUntil.IsZero() {
		if _, err := delivery.RetireSiteRecoveryPoint(ctx, profile.Repository, profile.PointID, profile.PointSHA256); !errors.Is(err, delivery.ErrRecoveryPointHeld) {
			t.Fatalf("site recovery did not protect the approved point: %v", err)
		}
	}
	if profile.ConsoleRecovery {
		setSiteRecoveryEnrollment(t, fixture.Profile, profile, false)
	}
	report, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID, input.Plan.SHA256)
	if err != nil || report.ObjectivesMet != fixture.ObjectivesMet || report.PointSHA256 != profile.PointSHA256 ||
		report.ObservedRPOMS < 1 || report.ObservedRTOMS < 1 || !report.FailureAt.Equal(profile.FailureAt) ||
		report.RowSampleSHA256 != profile.DatabaseSample.SHA256 || report.FileSampleSHA256 != profile.FileSHA256 {
		t.Fatalf("invalid joint recovery readback: %+v %v", report, err)
	}
	t.Logf("verified joint readback: RPO %d ms, RTO %d ms, met=%t", report.ObservedRPOMS, report.ObservedRTOMS, report.ObjectivesMet)
	if sealed != nil && *sealed != report {
		t.Fatal("reconciliation replaced the sealed recovery result")
	}
	if profile.NativeMySQL == nil {
		if report.Format != 2 || len(report.TreeSHA256) != 64 {
			t.Fatalf("missing complete website digest: %+v", report)
		}
		extra, err := os.CreateTemp(filepath.Join(profile.Destination, "website"), "extra-*")
		if err != nil {
			t.Fatal(err)
		}
		if err := extra.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID, input.Plan.SHA256); err == nil {
			t.Fatal("reconciliation accepted a non-sample change")
		}
		if err := os.Remove(extra.Name()); err != nil {
			t.Fatal(err)
		}
		if again, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID, input.Plan.SHA256); err != nil || again != report {
			t.Fatalf("clean website did not return the same report: %+v %v", again, err)
		}
	}
	var saved localruntime.Operation
	send("GET", opPath, "viewer", "", 200, &saved)
	if saved.Receipt == nil || saved.Receipt.Recovery == nil || *saved.Receipt.Recovery != report {
		t.Fatalf("API recovery evidence differs from the verified site report: %+v", saved.Receipt)
	}
	var ledger struct {
		Items []struct {
			ID          string
			Measurement struct {
				RPO int64 `json:"observed_rpo_ms,string"`
				RTO int64 `json:"observed_rto_ms,string"`
				Met bool  `json:"objectives_met"`
			}
		}
	}
	send("GET", "/v1/tenants/tenant/projects/project/recovery-operations?connector=site&kind=site-recovery-drill", "viewer", "", 200, &ledger)
	if len(ledger.Items) != 1 || ledger.Items[0].ID != input.ID ||
		ledger.Items[0].Measurement.RPO != report.ObservedRPOMS || ledger.Items[0].Measurement.RTO != report.ObservedRTOMS ||
		ledger.Items[0].Measurement.Met != report.ObjectivesMet {
		t.Fatalf("recovery ledger did not reflect verified measurements: %+v", ledger)
	}
	if sealed != nil {
		outcome := "met"
		if !report.ObjectivesMet {
			outcome = "missed_rpo"
		}
		ledger.Items = nil
		send("GET", recoveryLedgerPath+"?kind=site-recovery-drill&outcome="+outcome, "viewer", "", 200, &ledger)
		if len(ledger.Items) != 1 || ledger.Items[0].ID != input.ID {
			t.Fatalf("missing reconciled operation for outcome %s", outcome)
		}
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
 THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("evaluate reconciled recovery worked=%v err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule=local_recovery_objectives_unhealthy&status=all", "viewer", "", 200, &page)
		if report.ObjectivesMet {
			if len(page.Items) != 0 {
				t.Fatal("healthy recovery generated an alert")
			}
		} else if len(page.Items) != 1 || page.Items[0].SubjectID != "site/site-recovery-drill/"+profile.Name || page.Items[0].SourceStatus != "missed" || page.Items[0].Status != "open" {
			t.Fatal("missing open alert for reconciled RPO breach")
		}
	}
	if _, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID+"-wrong", input.Plan.SHA256); err == nil {
		t.Fatal("evidence from another recovery operation was accepted")
	}
	sample := filepath.Join(profile.Destination, "website", profile.FileSample)
	original, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sample, []byte("corrupt fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID, input.Plan.SHA256); err == nil {
		t.Fatal("changed website data was accepted during read-only verification")
	}
	if err := os.WriteFile(sample, original, 0600); err != nil {
		t.Fatal(err)
	}
}

func requestSiteRecoveryInConsole(t *testing.T, profile delivery.SiteRecoveryDrillProfile, path string,
	input localruntime.OperationInput, send func(string, string, string, string, int, any),
) {
	t.Helper()
	target, err := delivery.DescribeSiteRecoveryDrill(path)
	if err != nil || target == nil {
		t.Fatalf("missing joint recovery enrollment: %v", err)
	}
	const route = editConnector + "/site-recovery"
	waitCatalog := func(enrolled bool) {
		t.Helper()
		awaitLiveConnectorWorkflow(t, "joint recovery catalog", func() bool {
			var targets map[string]delivery.SiteRecoveryDrillTarget
			send(http.MethodGet, route+"-targets", "admin", "", 200, &targets)
			_, found := targets[target.ConsoleKey()]
			return found == enrolled
		})
	}
	prepare := func(id string) string {
		t.Helper()
		body := workspaceJSON(t, map[string]string{"id": id, "profile": target.ConsoleKey(), "generation": target.Generation})
		send(http.MethodPost, route+"-preflights", "viewer", body, 403, nil)
		send(http.MethodPost, route+"-preflights", "admin", body, 201, nil)
		item := route + "-preflights/" + id
		awaitLiveConnectorWorkflow(t, "joint recovery preview", func() bool {
			var result localruntime.ConnectorPreflightState
			send(http.MethodGet, item, "admin", "", 200, &result)
			if result.Status == "unavailable" || result.Status == "ineligible" {
				t.Fatalf("joint recovery preflight failed: %s", result.Status)
			}
			if result.Status != "ready" {
				return false
			}
			if result.Plan == nil || *result.Plan != input.Plan || strings.Contains(result.Plan.Manifest, profile.Repository) ||
				strings.Contains(result.Plan.Manifest, profile.FileSample) {
				t.Fatalf("preview is inconsistent or exposed private configuration: %+v", result.Plan)
			}
			return true
		})
		return item
	}
	waitCatalog(true)
	first := prepare("00000000-0000-4000-8000-000000000171")
	submit := workspaceJSON(t, map[string]string{"sha256": input.Plan.SHA256})
	setSiteRecoveryEnrollment(t, path, profile, false)
	waitCatalog(false)
	send(http.MethodPost, first+"/submit", "admin", submit, 409, nil)
	setSiteRecoveryEnrollment(t, path, profile, true)
	waitCatalog(true)
	item := prepare(input.ID)
	send(http.MethodPost, item+"/submit", "admin", submit, 201, nil)
	setSiteRecoveryEnrollment(t, path, profile, false)
	waitCatalog(false)
	op := editConnector + "/operations/" + input.ID
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: input.Plan.SHA256})
	send(http.MethodPut, op+"/review", "reviewer", review, 409, nil)
	setSiteRecoveryEnrollment(t, path, profile, true)
	waitCatalog(true)
}

func setSiteRecoveryEnrollment(t *testing.T, path string, profile delivery.SiteRecoveryDrillProfile, enabled bool) {
	t.Helper()
	profile.ConsoleRecovery = enabled
	stage := path + ".next"
	if err := os.WriteFile(stage, []byte(workspaceJSON(t, profile)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stage, path); err != nil {
		t.Fatal(err)
	}
}
