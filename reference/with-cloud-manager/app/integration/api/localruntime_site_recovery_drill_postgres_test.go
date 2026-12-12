//go:build linux || darwin

package apitest

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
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

type siteRecoveryDrillFixture struct {
	Profile       string `json:"profile"`
	Plan          string `json:"plan"`
	ObjectivesMet bool   `json:"objectives_met"`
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
	server := httptest.NewTLSServer(app)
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
	watchWorkspaceEditFixture(t, server, config)
	operations := editConnector + "/operations"
	opPath := operations + "/" + input.ID
	body := workspaceJSON(t, input)
	send("POST", operations, "viewer", body, 403, nil)
	send("POST", operations, "admin", body, 201, nil)
	send("PUT", opPath+"/receipt", "agent", workspaceJSON(t, localruntime.OperationReceipt{
		SHA256: input.Plan.SHA256, Status: "succeeded", State: "restored",
	}), 409, nil)
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: input.Plan.SHA256})
	send("PUT", opPath+"/review", "admin", review, 403, nil)
	if _, err := os.Stat(profile.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unapproved destination was published")
	}
	if _, err := delivery.PlanSiteRecoveryDrill(ctx, fixture.Profile); err != nil {
		t.Fatalf("database was mutated before independent approval: %v", err)
	}
	send("PUT", opPath+"/review", "reviewer", review, 200, nil)
	var op localruntime.Operation
	for until := time.Now().Add(45 * time.Second); time.Now().Before(until); {
		send("GET", opPath, "admin", "", 200, &op)
		if op.Receipt != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	state, status := "restored", "succeeded"
	if !fixture.ObjectivesMet {
		state, status = "recovery_objectives_missed", "rejected"
	}
	if op.Status != status || op.Receipt == nil || op.Receipt.State != state || op.WriteAuthorizedAt == nil {
		t.Fatalf("site recovery did not finish with the expected evidence: %+v", op)
	}
	report, err := delivery.VerifySiteRecoveryDrill(ctx, fixture.Profile, input.ID, input.Plan.SHA256)
	if err != nil || report.ObjectivesMet != fixture.ObjectivesMet || report.PointSHA256 != profile.PointSHA256 ||
		report.ObservedRPOMS < 1 || report.ObservedRTOMS < 1 || !report.FailureAt.Equal(profile.FailureAt) ||
		report.RowSampleSHA256 != profile.DatabaseSample.SHA256 || report.FileSampleSHA256 != profile.FileSHA256 {
		t.Fatalf("invalid joint recovery readback: %+v %v", report, err)
	}
	var saved localruntime.Operation
	send("GET", opPath, "viewer", "", 200, &saved)
	if saved.Receipt == nil || saved.Receipt.Recovery == nil || *saved.Receipt.Recovery != report {
		t.Fatalf("API recovery evidence differs from the verified site report: %+v", saved.Receipt)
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
