package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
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
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		SELECT 'lab','many-'||n,'compute','tencent-cvm','fixture-many-'||n,'fixture/private-many','write_enabled'
		FROM generate_series(1,129) n`)
	requireFreshnessStatus(t, freshnessRequest(t, handler, path, freshnessToken), http.StatusUnprocessableEntity)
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
