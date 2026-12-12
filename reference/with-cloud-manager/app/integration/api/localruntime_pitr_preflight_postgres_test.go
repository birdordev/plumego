package apitest

import (
	"crypto/sha256"
	"database/sql"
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

func TestPITRConsolePreflightLeaseAndApproval(t *testing.T) {
	for _, engine := range []string{"postgres", "mysql"} {
		t.Run(engine, func(t *testing.T) {
			checkPITRConsolePreflight(t, engine)
		})
	}
}

func checkPITRConsolePreflight(t *testing.T, engine string) {
	t.Helper()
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
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	const id = "00000000-0000-4000-8000-000000000065"
	const route = editConnector + "/pitr"
	const item = route + "-preflights/" + id
	const operation = editConnector + "/operations/" + id
	hash := strings.Repeat("a", 64)
	failure := time.Now().UTC().Add(-time.Minute)
	input, target := pitrConsoleFixture(t, engine, id, hash, failure)
	key := target.ConsoleKey()
	targets := map[string]delivery.PITRConsoleTarget{key: target}
	empty := map[string]delivery.PITRConsoleTarget{}
	claimURL := route + "-preflight-claim"
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send(http.MethodPut, editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send(http.MethodGet, route+"-targets", "viewer", nil, 403, nil)
	request := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send(http.MethodPost, route+"-preflights", "admin", request, 409, nil)
	send(http.MethodPost, claimURL, "agent", targets, 200, nil)
	var pending localruntime.ConnectorPreflightState
	send(http.MethodPost, route+"-preflights", "admin", request, 201, &pending)
	if time.Until(pending.ExpiresAt) < 119*time.Minute {
		t.Fatal("PITR preflight did not get a long bounded validation window")
	}
	type workClaim struct {
		Work  map[string]string `json:"work"`
		Lease string            `json:"lease"`
	}
	var claim workClaim
	send(http.MethodPost, claimURL, "agent", targets, 200, &claim)
	if claim.Lease == "" || claim.Work["profile"] != key || claim.Work["generation"] != target.Generation {
		t.Fatal("connector did not receive the leased recovery selection")
	}
	renewal := func(lease string, entries map[string]delivery.PITRConsoleTarget) map[string]any {
		return map[string]any{"lease": lease, "targets": entries}
	}
	send(http.MethodPost, item+"/renew", "admin", renewal(claim.Lease, targets), 403, nil)
	send(http.MethodPost, item+"/renew", "agent", renewal(strings.Repeat("z", 26), targets), 409, nil)
	send(http.MethodPost, item+"/renew", "agent", renewal(claim.Lease, empty), 409, nil)
	setPITRTestLease(t, db, id, 5)
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_connectors SET pitr_targets_at=clock_timestamp()-interval '50 seconds'"); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, item+"/renew", "agent", renewal(claim.Lease, targets), 200, nil)
	var left float64
	if err := db.QueryRowContext(t.Context(), `SELECT extract(epoch from (lease_until-clock_timestamp()))
		FROM cmp_local_pitr_preflights WHERE id=$1`, id).Scan(&left); err != nil || left < 20 {
		t.Fatalf("lease renewal was not applied: %.2f, %v", left, err)
	}
	var catalog map[string]delivery.PITRConsoleTarget
	send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
	if len(catalog) != 1 || !catalog[key].Matches(target) {
		t.Fatal("renewal did not refresh the recovery catalog")
	}
	setPITRTestLease(t, db, id, -1)
	send(http.MethodPost, item+"/renew", "agent", renewal(claim.Lease, targets), 409, nil)
	var next workClaim
	send(http.MethodPost, claimURL, "agent", targets, 200, &next)
	if next.Lease == "" || claim.Lease == next.Lease {
		t.Fatal("reclaim did not fence the original lease")
	}
	send(http.MethodPut, item+"/receipt", "agent", map[string]any{"lease": claim.Lease, "status": "ready", "plan": input.Plan}, 409, nil)
	send(http.MethodPut, item+"/receipt", "agent", map[string]any{"lease": next.Lease, "status": "ready", "plan": input.Plan}, 200, nil)
	var ready localruntime.ConnectorPreflightState
	send(http.MethodGet, item, "admin", nil, 200, &ready)
	var validSubmissionWindow bool
	if err := db.QueryRowContext(t.Context(), `SELECT $1::timestamptz BETWEEN statement_timestamp()
		AND statement_timestamp()+interval '3 minutes'`, ready.ExpiresAt).Scan(&validSubmissionWindow); err != nil {
		t.Fatal(err)
	}
	if ready.Status != "ready" || ready.Plan == nil || *ready.Plan != input.Plan || !validSubmissionWindow {
		t.Fatal("ready plan or submission window differs from the checked result")
	}
	send(http.MethodPost, item+"/renew", "agent", renewal(next.Lease, targets), 409, nil)
	send(http.MethodPost, editConnector+"/operations", "admin", input, 400, nil)
	submit := map[string]string{"sha256": input.Plan.SHA256}
	send(http.MethodPost, claimURL, "agent", empty, 200, nil)
	send(http.MethodPost, item+"/submit", "admin", submit, 409, nil)
	send(http.MethodPost, claimURL, "agent", targets, 200, nil)
	send(http.MethodPost, item+"/submit", "admin", submit, 201, nil)
	send(http.MethodPost, item+"/submit", "admin", submit, 201, nil)
	review := localruntime.OperationReview{SHA256: input.Plan.SHA256, Action: "approve"}
	send(http.MethodPut, operation+"/review", "admin", review, 403, nil)
	send(http.MethodPut, operation+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send(http.MethodPost, editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Lease == "" || work.Operation == nil || work.Operation.Plan != input.Plan {
		t.Fatal("submission did not lease the exact preflight plan")
	}
	auth := map[string]string{"lease": work.Lease, "sha256": input.Plan.SHA256}
	send(http.MethodPost, operation+"/authorize", "agent", auth, 200, nil)
	send(http.MethodPost, claimURL, "agent", empty, 200, nil)
	send(http.MethodPost, operation+"/authorize", "agent", auth, 409, nil)
	send(http.MethodPost, operation+"/renew", "agent", auth, 409, nil)
}

func setPITRTestLease(t *testing.T, db *sql.DB, id string, seconds int) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_pitr_preflights
		SET lease_until=statement_timestamp()+make_interval(secs=>$2::int) WHERE id=$1`, id, seconds); err != nil {
		t.Fatal(err)
	}
}

func pitrConsoleFixture(t *testing.T, engine, id, hash string, failure time.Time) (localruntime.OperationInput, delivery.PITRConsoleTarget) {
	t.Helper()
	plan, _ := pitrFixture(t, engine, "isolated-restore", hash, failure, true)
	generation := sha256.Sum256([]byte("site-pitr-catalog-v1\x00" + hash))
	mark := hex.EncodeToString(generation[:])
	var target delivery.PITRConsoleTarget
	if engine == "postgres" {
		var summary delivery.PostgresPITRApproval
		if err := json.Unmarshal([]byte(plan.Manifest), &summary); err != nil {
			t.Fatal(err)
		}
		summary.CatalogGeneration = mark
		target, plan.Manifest = summary.ConsoleTarget(), workspaceJSON(t, summary)
	} else {
		var summary delivery.MySQLPITRApproval
		if err := json.Unmarshal([]byte(plan.Manifest), &summary); err != nil {
			t.Fatal(err)
		}
		summary.CatalogGeneration = mark
		target, plan.Manifest = summary.ConsoleTarget(), workspaceJSON(t, summary)
	}
	fingerprint := sha256.Sum256([]byte(plan.Manifest))
	plan.SHA256 = hex.EncodeToString(fingerprint[:])
	return localruntime.OperationInput{ID: id, Plan: plan}, target
}
