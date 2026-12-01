package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceProjectRolloutSnapshot(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET mode='write_enabled' WHERE (tenant_id,account_id) IN (('lab','tc'),('foreign','tc'));
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id,allow_write) VALUES ('lab','ali','shared',true);
		INSERT INTO cmp_account_operation_rollouts (tenant_id,account_id,revision,rules) VALUES
		('lab','ali',1,'[{"region":"cn-test","action":"stop"}]'),
		('lab','ali',2,'[{"region":"cn-test","action":"start"}]'),
		('lab','tc',1,'[]')`)
	const path = "/v1/tenants/lab/projects/compute/operation-rollout"
	for other, status := range map[string]int{
		strings.Replace(path, "/lab/", "/foreign/", 1):    http.StatusForbidden,
		strings.Replace(path, "/compute/", "/denied/", 1): http.StatusForbidden,
		path + "?account=ali":                             http.StatusBadRequest,
	} {
		requireFreshnessStatus(t, freshnessRequest(t, handler, other, freshnessToken), status)
	}
	requireFreshnessStatus(t, freshnessRequest(t, handler, path, ""), http.StatusUnauthorized)
	read := func(target string) operations.ProjectRolloutSnapshot {
		t.Helper()
		res := freshnessRequest(t, handler, target, freshnessToken)
		requireFreshnessStatus(t, res, http.StatusOK)
		if res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), "fixture/private") ||
			strings.Contains(res.Body.String(), "fixture-tc") || strings.Contains(res.Body.String(), "fixture-ali") || strings.Contains(res.Body.String(), "fixture-hw") {
			t.Fatalf("rollout response escaped its read-only evidence contract: %s", res.Body)
		}
		var result operations.ProjectRolloutSnapshot
		testsupport.DecodeProjectData(t, res, &result)
		if err := result.Validate(); err != nil {
			t.Fatal(err)
		}
		return result
	}
	owned := read(path)
	if len(owned.Accounts) != 2 || owned.Accounts[0].Account != "ali" || owned.Accounts[0].Revision != 2 || owned.Accounts[0].CredentialRevision != 1 ||
		len(owned.Accounts[0].Rules) != 1 || owned.Accounts[0].Rules[0].Action != "start" || owned.Accounts[0].Shared ||
		owned.Accounts[1].Account != "tc" || owned.Accounts[1].Revision != 1 || len(owned.Accounts[1].Rules) != 0 {
		t.Fatalf("unexpected writable account snapshot: %+v", owned)
	}
	sharedPath := strings.Replace(path, "/compute/", "/shared/", 1)
	shared := read(sharedPath)
	if len(shared.Accounts) != 1 || shared.Accounts[0].Account != "ali" || !shared.Accounts[0].Shared ||
		shared.Accounts[0].BindingFingerprint != owned.Accounts[0].BindingFingerprint {
		t.Fatalf("read-only share leaked or writable share omitted: %+v", shared)
	}
	execFreshness(t, db, `UPDATE cmp_cloud_account_grants SET allow_write=false WHERE (tenant_id,account_id,project_id)=('lab','ali','shared')`)
	if empty := read(sharedPath); len(empty.Accounts) != 0 {
		t.Fatalf("revoked writable share is still visible: %+v", empty)
	}
	assertRolloutSnapshotSurface(t, handler)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET mode='write_enabled' WHERE (tenant_id,account_id)=('lab','hw')`)
	all := read(path)
	want := []identity.CloudAccountBinding{
		{Provider: "alibaba-ecs", RemoteIdentity: "fixture-ali", CredentialRef: "fixture/private-ali"},
		{Provider: "huawei-ecs", RemoteIdentity: "fixture-hw", CredentialRef: "fixture/private-hw"},
		{Provider: "tencent-cvm", RemoteIdentity: "fixture-tc", CredentialRef: "fixture/private-tc"},
	}
	if len(all.Accounts) != len(want) {
		t.Fatal("rollout snapshot did not include all writable providers")
	}
	for i, account := range all.Accounts {
		if account.Provider != want[i].Provider || account.BindingFingerprint != want[i].Fingerprint() {
			t.Fatalf("wrong binding fingerprint for %s", account.Provider)
		}
	}
	assertReleasePlanSnapshot(t, db, handler)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		SELECT 'lab','many-'||n,'compute','tencent-cvm','fixture-many-'||n,'fixture/private-many','write_enabled'
		FROM generate_series(1,129) n`)
	requireFreshnessStatus(t, freshnessRequest(t, handler, path, freshnessToken), http.StatusUnprocessableEntity)
}

func assertReleasePlanSnapshot(t *testing.T, db *sql.DB, handler http.Handler) {
	t.Helper()
	execFreshness(t, db, `INSERT INTO cmp_account_operation_rollouts (tenant_id,account_id,revision,rules) VALUES
		('lab','tc',2,'[{"region":"cn-test","action":"start"}]'),
		('lab','hw',1,'[{"region":"cn-test","action":"start"}]')`)
	revision := strings.Repeat("f", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	now := time.Now().UTC().Truncate(time.Microsecond)
	var cases []map[string]string
	for _, entry := range []struct{ account, provider string }{{"ali", "alibaba-ecs"}, {"tc", "tencent-cvm"}, {"hw", "huawei-ecs"}} {
		cases = append(cases, map[string]string{"name": entry.account + "-start", "provider": entry.provider, "account": entry.account, "region": "cn-test",
			"action": "start", "expected_status": "succeeded"})
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "revision": revision, "environment": "fixture", "api_base": server.URL,
		"tenant": "lab", "project": "compute", "from": now.Add(time.Minute), "until": now.Add(time.Hour),
		"reviewer_public_key": strings.Repeat("a", 64), "require_api_revision": true, "require_rollout_coverage": true, "cases": cases})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "release-policy.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"check-release-plan", "lab", "compute", "--policy", file}
	var out bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, freshnessToken, nil, &out, server.Client().Transport); err != nil ||
		!strings.Contains(out.String(), `"passed":true`) {
		t.Fatalf("approved plan did not match the primary database: %s %v", out.String(), err)
	}
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET mode='read_only' WHERE (tenant_id,account_id)=('lab','hw')`)
	out.Reset()
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, freshnessToken, nil, &out, server.Client().Transport); err == nil ||
		!strings.Contains(out.String(), `"code":"rollout_rule_not_enabled","case":"hw-start"`) {
		t.Fatalf("plan did not detect that the approved account became read-only: %s %v", out.String(), err)
	}
}

func assertRolloutSnapshotSurface(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var out bytes.Buffer
	var cli operations.ProjectRolloutSnapshot
	err := commands.RunOperationsClient(t.Context(), []string{"rollout", "lab", "compute"},
		server.URL, freshnessToken, nil, &out, server.Client().Transport)
	if err != nil || json.Unmarshal(out.Bytes(), &cli) != nil || len(cli.Accounts) != 2 || cli.Accounts[0].Revision != 2 || cli.Accounts[0].BindingFingerprint == "" {
		t.Fatalf("unexpected rollout CLI output: %s %v", &out, err)
	}
	res := freshnessRequest(t, handler, "/openapi.json", "")
	requireFreshnessStatus(t, res, http.StatusOK)
	var spec openapi.Document
	if err := json.Unmarshal(res.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	op := spec.Paths["/v1/tenants/{tenant}/projects/{project}/operation-rollout"].Get
	if op == nil || op.OperationID != "getProjectOperationRollout" || op.Responses["422"].Description == "" {
		t.Fatalf("rollout snapshot is missing from the strict schema: %+v", op)
	}
	accounts := op.Responses["200"].Content["application/json"].Schema.Properties["data"].Properties["accounts"]
	if accounts.Items == nil || accounts.Items.Properties["credential_revision"].Type != "string" || accounts.Items.Properties["binding_fingerprint"].Type != "string" {
		t.Fatal("rollout snapshot schema must declare credential revision and identity binding strings")
	}
}
