package apitest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceOperationCLIChanges(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	for _, migrate := range []func() error{
		func() error { return identity.Migrate(ctx, db) },
		func() error { return identity.MigrateServiceTokens(ctx, db) },
		func() error { return inventory.Migrate(ctx, db) },
		func() error { return operations.Migrate(ctx, db) },
	} {
		if err := migrate(); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, params ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, params...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant');
	    INSERT INTO cmp_projects VALUES ('tenant','project'),('tenant','other');
	    INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
	    ('tenant','operator','service','fixture','operator'),('tenant','reviewer','service','fixture','reviewer');
	    INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
	    ('tenant','project','operator','operator'),('tenant','project','reviewer','approver'),('tenant','other','reviewer','approver');
	    INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode) VALUES
	    ('tenant','aws','project','aws-ec2','fixture/aws','aws:fixture','write_enabled'),
	    ('tenant','neutron','project','openstack','fixture/stack','site:project','write_enabled');
	    INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
	    SELECT 'tenant','aws','us-east-1',kind,1,now() FROM (VALUES ('instance'),('image'),('subnet'),('security-group'),('security-group-rule')) AS v(kind);
	    INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
	    SELECT scope_id,asset,asset,status,1 FROM cmp_inventory_scopes AS s
	    JOIN (VALUES ('instance','i-01234567','running'),('image','ami-01234567','available'),
	    ('subnet','subnet-01234567','available'),('security-group','sg-01234567','')) AS v(kind,asset,status) USING (kind);
	    UPDATE cmp_inventory_objects SET links='[{"kind":"network","id":"vpc-01234567","relation":"in_network"}]'
	    WHERE external_id IN ('sg-01234567','subnet-01234567');
	    INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation,links)
	    SELECT scope_id,'sgr-01234567','ingress tcp 443-443 192.0.2.0/24','available',1,
	    '[{"kind":"security-group","id":"sg-01234567","relation":"in_security_group"}]'
	    FROM cmp_inventory_scopes WHERE kind='security-group-rule';
	    INSERT INTO cmp_instance_offerings VALUES ('tenant','aws','us-east-1','t3.micro');`)
	const operator, reviewer = "fixture-operation-cli-operator-token", "fixture-operation-cli-reviewer-token"
	for principal, secret := range map[string]string{"operator": operator, "reviewer": reviewer} {
		digest := sha256.Sum256([]byte(secret))
		exec("INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at) VALUES ($1,'tenant',$2,now()+interval '5 minutes')",
			digest[:], principal)
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var lossCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Idempotency-Key") == "cli-lost-response" && lossCalls.Add(1) == 1 {
			receipt := httptest.NewRecorder()
			app.ServeHTTP(receipt, r)
			if receipt.Code != http.StatusAccepted {
				t.Errorf("expected successful durable submission: %d", receipt.Code)
			}
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
			return
		}
		app.ServeHTTP(w, r)
	}))
	defer server.Close()
	call := func(secret, input, errorText string, args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		err := commands.RunOperationsClient(ctx, args, server.URL, secret, strings.NewReader(input), &out, nil)
		if errorText != "" {
			if err == nil || !strings.Contains(err.Error(), errorText) || out.Len() != 0 {
				t.Fatalf("CLI %v expected error %q output=%q error=%v", args, errorText, out.String(), err)
			}
		} else if err != nil || !json.Valid(out.Bytes()) {
			t.Fatalf("CLI %v output=%q error=%v", args, out.String(), err)
		}
		return out.Bytes()
	}
	decode := func(data []byte, action, status string) operations.Operation {
		t.Helper()
		var op operations.Operation
		if err := json.Unmarshal(data, &op); err != nil || op.ID == "" || op.Action != action || op.Status != status {
			t.Fatalf("invalid %s extended receipt: %s error=%v", action, data, err)
		}
		return op
	}
	preview := call(operator, "", "", "preview-delete", "tenant", "project", "--account", "aws", "--region", "us-east-1", "--asset-id", "i-01234567")
	var impact operations.DeletionPreview
	if err := json.Unmarshal(preview, &impact); err != nil || impact.OwnershipRevision < 1 || impact.Protected || !impact.ApprovalRequired {
		t.Fatalf("invalid deletion preview: %s error=%v", preview, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_instance_operations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("preview submitted %d operation(s), error=%v", count, err)
	}
	const deletion = `{"account":"aws","region":"us-east-1","asset_id":"i-01234567","action":"delete"}`
	call(operator, deletion, "HTTP 412", "submit", "tenant", "project", "--idempotency-key", "cli-delete", "--if-match", "999")
	submit := []string{"submit", "tenant", "project", "--idempotency-key", "cli-delete", "--if-match", strconv.FormatInt(impact.OwnershipRevision, 10)}
	op := decode(call(operator, deletion, "", submit...), "delete", "awaiting_approval")
	if replay := decode(call(operator, deletion, "", submit...), "delete", "awaiting_approval"); replay.ID != op.ID {
		t.Fatal("submission replay created a different operation")
	}
	call(operator, strings.ReplaceAll(deletion, "delete", "stop"), "HTTP 409", submit...)
	approve := []string{"approve", "tenant", "project", op.ID, "--decision", "approve"}
	call(operator, "", "HTTP 403", approve...)
	call(reviewer, "", "HTTP 403", "approve", "tenant", "other", op.ID, "--decision", "approve")
	decode(call(reviewer, "", "", approve...), "delete", "queued")
	decode(call(reviewer, "", "", approve...), "delete", "queued")
	var queueRows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_operation_tasks WHERE id=$1", op.ID).Scan(&queueRows); err != nil || queueRows != 1 {
		t.Fatalf("approval replay scheduled %d jobs: %v", queueRows, err)
	}
	exec("UPDATE cmp_instance_operations SET status='needs_review',provider_request_id='req-delete' WHERE operation_id=$1", op.ID)
	exec("UPDATE cmp_operation_tasks SET status='done' WHERE id=$1", op.ID)
	resolve := []string{"resolve", "tenant", "project", op.ID, "--decision", "failed", "--evidence-ref", "incident/delete"}
	call(reviewer, "", "HTTP 409", append(resolve, "--provider-request-id", "req-wrong")...)
	decode(call(reviewer, "", "", append(resolve, "--provider-request-id", "req-delete")...), "delete", "failed")

	const instance = `{"account":"aws","region":"us-east-1","name":"app","image_id":"ami-01234567","size":"t3.micro",
	    "network_id":"subnet-01234567","security_group_id":"sg-01234567"}`
	decode(call(operator, instance, "", "create-instance", "tenant", "project", "--idempotency-key", "cli-create"), "create", "queued")
	const group = `{"account":"neutron","region":"RegionOne","kind":"security-group","name":"private"}`
	create := []string{"create-network", "tenant", "project", "--idempotency-key", "cli-lost-response"}
	call(operator, group, "operations API request failed", create...)
	if lossCalls.Load() != 1 {
		t.Fatalf("CLI resent a submitted request %d times", lossCalls.Load())
	}
	var durableID string
	var createdAt time.Time
	if err := db.QueryRowContext(ctx, "SELECT operation_id,created_at FROM cmp_instance_operations WHERE idempotency_key='cli-lost-response'").Scan(&durableID, &createdAt); err != nil {
		t.Fatal(err)
	}
	readCounts := func() [3]int {
		t.Helper()
		var counts [3]int
		if err := db.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM cmp_instance_operations WHERE idempotency_key='cli-lost-response'),
			(SELECT count(*) FROM cmp_operation_tasks WHERE id=$1),
			(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1)`, durableID).
			Scan(&counts[0], &counts[1], &counts[2]); err != nil {
			t.Fatal(err)
		}
		return counts
	}
	before := readCounts()
	lookup := []string{"get-receipt", "tenant", "project", "--idempotency-key", "cli-lost-response"}
	resultJSON := call(operator, "", "", lookup...)
	var receipt operations.AdmissionReceipt
	if err := json.Unmarshal(resultJSON, &receipt); err != nil || receipt.ID != durableID || receipt.Status != "queued" || !receipt.CreatedAt.Equal(createdAt) {
		t.Fatalf("unexpected read-only receipt: %s, error=%v", resultJSON, err)
	}
	call(reviewer, "", "HTTP 404", lookup...)
	call(reviewer, "", "HTTP 404", "get-receipt", "tenant", "other", "--idempotency-key", "cli-lost-response")
	call(operator, "", "HTTP 403", "get-receipt", "tenant", "other", "--idempotency-key", "cli-lost-response")
	if after := readCounts(); before[0] != 1 || before[1] != 1 || before[2] < 1 || after != before || lossCalls.Load() != 1 {
		t.Fatalf("receipt lookup changed operation/task/event counts %v -> %v or repeated the POST (%d calls)", before, after, lossCalls.Load())
	}
	assertAdmissionReceiptHTTP(t, app, operator, reviewer, durableID)
	groupOp := decode(call(operator, group, "", create...), "create-security-group", "queued")
	if groupOp.ID != durableID || lossCalls.Load() != 2 {
		t.Fatalf("group receipt %q does not match durable intent %q", groupOp.ID, durableID)
	}
	exec("UPDATE cmp_instance_operations SET status='needs_review' WHERE operation_id=$1", groupOp.ID)
	exec("UPDATE cmp_operation_tasks SET status='done' WHERE id=$1", groupOp.ID)
	retry := []string{"retry-observation", "tenant", "project", groupOp.ID, "--evidence-ref", "incident/group"}
	call(operator, "", "HTTP 403", retry...)
	decode(call(reviewer, "", "", retry...), "create-security-group", "observing")
	decode(call(reviewer, "", "", retry...), "create-security-group", "observing")

	const rule = `{"account":"aws","region":"us-east-1","kind":"security-group-rule","parent_id":"sg-01234567",
	    "rule":{"direction":"ingress","protocol":"tcp","from_port":443,"to_port":443,"remote_cidr":"192.0.2.0/24"}}`
	createRule := []string{"create-network", "tenant", "project", "--idempotency-key", "cli-rule"}
	call(operator, rule, "HTTP 412", createRule...)
	createRule = append(createRule, "--if-match", "1")
	call(operator, strings.Replace(rule, "192.0.2.0/24", "192.0.2.1/24", 1), "HTTP 400", createRule...)
	ruleOp := decode(call(operator, rule, "", createRule...), "create-security-group-rule", "awaiting_approval")
	result := decode(call(reviewer, "", "", "get", "tenant", "project", ruleOp.ID), "create-security-group-rule", "awaiting_approval")
	intent := result.NetworkIntent
	if intent == nil || intent.Rule == nil || intent.Rule.RemoteCIDR != "192.0.2.0/24" ||
		intent.Rule.FromPort != 443 || intent.ParentID != "sg-01234567" || intent.ParentRevision != 1 {
		t.Fatalf("CLI did not expose the exact rule for approval: %+v", intent)
	}
	decode(call(reviewer, "", "", "approve", "tenant", "project", ruleOp.ID, "--decision", "approve"), "create-security-group-rule", "queued")
	const revoke = `{"account":"aws","region":"us-east-1","parent_id":"sg-01234567","rule_id":"sgr-01234567"}`
	revokeCLI := []string{"revoke-security-rule", "tenant", "project", "--idempotency-key", "cli-revoke", "--if-match", "1"}
	revocation := decode(call(operator, revoke, "", revokeCLI...), "revoke-security-group-rule", "awaiting_approval")
	gotRevocation := decode(call(reviewer, "", "", "get", "tenant", "project", revocation.ID), "revoke-security-group-rule", "awaiting_approval")
	if gotRevocation.NetworkIntent == nil || gotRevocation.NetworkIntent.Name != "ingress tcp 443-443 192.0.2.0/24" ||
		gotRevocation.NetworkIntent.ParentID != "sg-01234567" || gotRevocation.AssetID != "sgr-01234567" {
		t.Fatalf("reviewer did not receive the frozen rule: %+v", gotRevocation)
	}
	decode(call(reviewer, "", "", "approve", "tenant", "project", revocation.ID, "--decision", "approve"), "revoke-security-group-rule", "queued")
}

func assertAdmissionReceiptHTTP(t *testing.T, app http.Handler, operator, reviewer, operationID string) {
	t.Helper()
	const path = "/v1/tenants/tenant/projects/project/operations/by-idempotency-key"
	for _, tc := range []struct {
		name, token, query, body string
		keys                     []string
		status                   int
	}{
		{name: "owned", token: operator, keys: []string{"cli-lost-response"}, status: http.StatusOK},
		{name: "no credentials", keys: []string{"cli-lost-response"}, status: http.StatusUnauthorized},
		{name: "missing key", token: operator, status: http.StatusBadRequest},
		{name: "duplicate header", token: operator, keys: []string{"cli-lost-response", "cli-lost-response"}, status: http.StatusBadRequest},
		{name: "combined header", token: operator, keys: []string{"first,second"}, status: http.StatusBadRequest},
		{name: "long key", token: operator, keys: []string{strings.Repeat("a", 129)}, status: http.StatusBadRequest},
		{name: "query", token: operator, query: "?key=cli-lost-response", keys: []string{"cli-lost-response"}, status: http.StatusBadRequest},
		{name: "body", token: operator, body: "{}", keys: []string{"cli-lost-response"}, status: http.StatusBadRequest},
		{name: "unknown key", token: operator, keys: []string{"missing-lookup"}, status: http.StatusNotFound},
		{name: "other principal", token: reviewer, keys: []string{"cli-lost-response"}, status: http.StatusNotFound},
	} {
		t.Run("receipt/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+tc.query, strings.NewReader(tc.body))
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			for _, key := range tc.keys {
				req.Header.Add("Idempotency-Key", key)
			}
			res := httptest.NewRecorder()
			app.ServeHTTP(res, req)
			if res.Code != tc.status || res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), "cli-lost-response") {
				t.Fatalf("unexpected response: status=%d cache=%q body=%s", res.Code, res.Header().Get("Cache-Control"), res.Body)
			}
			if tc.status == http.StatusOK {
				var response struct{ Data map[string]json.RawMessage }
				if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil || len(response.Data) != 3 ||
					string(response.Data["id"]) != strconv.Quote(operationID) || response.Data["status"] == nil || response.Data["created_at"] == nil {
					t.Fatalf("unexpected admission receipt data: %s, error=%v", res.Body, err)
				}
			} else if strings.Contains(res.Body.String(), operationID) {
				t.Fatalf("error disclosed the operation ID: %s", res.Body)
			}
		})
	}
	res := httptest.NewRecorder()
	app.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/openapi.json", nil))
	var spec openapi.Document
	if err := json.Unmarshal(res.Body.Bytes(), &spec); res.Code != http.StatusOK || err != nil {
		t.Fatalf("cannot read strict OpenAPI: status=%d, error=%v", res.Code, err)
	}
	op := spec.Paths["/v1/tenants/{tenant}/projects/{project}/operations/by-idempotency-key"].Get
	if op == nil || op.OperationID != "getProjectOperationAdmissionReceipt" || len(op.Security) == 0 || len(op.Parameters) != 3 {
		t.Fatalf("missing admission receipt OpenAPI: %+v", op)
	}
	var keyRequired bool
	for _, param := range op.Parameters {
		if param.In == "header" && param.Name == "Idempotency-Key" && param.Required && param.Schema.Type == "string" {
			keyRequired = true
		}
	}
	data := op.Responses["200"].Content["application/json"].Schema.Properties["data"].Properties
	if !keyRequired || data["id"].Type != "string" || data["status"].Type != "string" || data["created_at"].Format != "date-time" ||
		op.Responses["404"].Description == "" || op.Responses["503"].Description == "" {
		t.Fatal("admission receipt OpenAPI must declare its key, response fields, and lookup errors")
	}
}
