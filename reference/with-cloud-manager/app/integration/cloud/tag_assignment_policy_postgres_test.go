package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceTagAssignmentPolicy(t *testing.T) {
	db, api := setupBillingSummary(t)
	ctx := t.Context()
	store := inventory.NewStore(db)
	const limited = "fixture-owner-and-data-admin-service-token"
	digest := sha256.Sum256([]byte(limited))
	execBillingSummary(t, db, `INSERT INTO cmp_projects VALUES ('tenant','data'),('tenant','private');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','limited','service','test','limited');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES
			('tenant','data','admin','admin'),('tenant','private','admin','admin'),
			('tenant','finance','limited','admin'),('tenant','data','limited','admin');
		INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES
			('tenant','ali','shared'),('tenant','hw','shared'),('tenant','tc','data'),('tenant','ali','data'),('tenant','hw','data');`)
	execBillingSummary(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','limited',clock_timestamp()+interval '1 hour')`, digest[:])

	for _, tc := range []struct{ account, region string }{{"tc", "ap-guangzhou"}, {"ali", "cn-hangzhou"}, {"hw", "cn-north-4"}} {
		t.Run(tc.account, func(t *testing.T) {
			path := projectBudgetRoot + "/cloud-accounts/" + tc.account + "/tag-assignment"
			call := func(method, endpoint, token, match, body string, status int) inventory.TagAssignmentPolicy {
				t.Helper()
				response := scheduleResponse(t, api, method, endpoint, token, match, body, status)
				var policy inventory.TagAssignmentPolicy
				if status == 200 {
					testsupport.DecodeProjectData(t, response, &policy)
					if response.Header().Get("ETag") != strconv.Quote(strconv.FormatInt(policy.Revision, 10)) ||
						response.Header().Get("Cache-Control") != "no-store" || policy.Rules == nil {
						t.Fatalf("unexpected tag rule HTTP contract: %v %+v", response.Header(), policy)
					}
				}
				return policy
			}
			empty := call("GET", path, summaryAdmin, "", "", 200)
			if empty.Revision != 0 || empty.AccountRevision != 1 || len(empty.Rules) != 0 {
				t.Fatalf("unexpected empty policy: %+v", empty)
			}
			execBillingSummary(t, db, `INSERT INTO cmp_asset_tag_rules VALUES ('tenant',$1,'team','ops','shared')`, tc.account)
			before := call("GET", path, summaryAdmin, "", "", 200)
			if before.Revision != 1 || len(before.Rules) != 1 || before.Rules[0].TargetProject != "shared" {
				t.Fatalf("legacy rule was not versioned: %+v", before)
			}
			const replacement = `{"account_revision":"1","rules":[{"key":"team","value":"ops","target_project":"data"}]}`
			call("PUT", path, summaryAdmin, `"0"`, replacement, 412)
			call("PUT", path, summaryAdmin, `"1"`, strings.Replace(replacement, `"1"`, `"2"`, 1), 412)
			call("PUT", path, limited, `"1"`, replacement, 403)
			call("PUT", path, summaryAdmin, `"1"`, strings.Replace(replacement, `"data"`, `"private"`, 1), 403)
			call("PUT", path, summaryAdmin, `"1"`, `{"account_revision":"1","rules":null}`, 400)
			call("GET", strings.Replace(path, "/finance/", "/shared/", 1), summaryAdmin, "", "", 403)
			call("GET", strings.Replace(path, "/tenant/", "/outside/", 1), summaryAdmin, "", "", 403)
			call("GET", path, summaryViewer, "", "", 403)

			scan := func(tags map[string]string) {
				t.Helper()
				claim, err := store.Claim(ctx, inventory.Key{Tenant: "tenant", Account: tc.account, Region: tc.region, Kind: provider.Instance}, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				_, done, err := store.ScanPage(ctx, claim, managedDiscovery(func(context.Context, string) (provider.Page, error) {
					return provider.Page{Objects: []provider.Object{{ID: "automatic", Tags: tags}, {ID: "manual", Tags: tags}}}, nil
				}))
				if err != nil || !done {
					t.Fatalf("scan not applied: %v %v", done, err)
				}
			}
			readAsset := func(project, id string) inventory.Asset {
				t.Helper()
				page, err := store.List(ctx, summaryAdmin, inventory.Query{Tenant: "tenant", Project: project, Account: tc.account, Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				for _, item := range page.Items {
					if item.ID == id {
						return item
					}
				}
				return inventory.Asset{}
			}
			scan(map[string]string{"team": "ops"})
			manual := readAsset("shared", "manual")
			if manual.OwnershipSource != "tag_rule" || manual.Project != "shared" {
				t.Fatalf("initial rule did not assign the asset: %+v", manual)
			}
			if _, err := store.TransferOwnership(ctx, summaryAdmin, identity.Scope{Tenant: "tenant", Project: "shared"},
				manual.OwnershipRevision, inventory.OwnershipTransfer{Account: tc.account, Region: tc.region, AssetID: "manual",
					Kind: provider.Instance, TargetProject: "finance"}); err != nil {
				t.Fatal(err)
			}
			updated := call("PUT", path, summaryAdmin, `"1"`, replacement, 200)
			if updated.Revision != 2 || len(updated.Rules) != 1 || updated.Rules[0].TargetProject != "data" {
				t.Fatalf("replacement did not advance policy: %+v", updated)
			}
			if replay := call("PUT", path, summaryAdmin, `"2"`, replacement, 200); replay.Revision != 2 {
				t.Fatalf("identical policy caused a revision change: %+v", replay)
			}
			call("PUT", path, limited, `"2"`, `{"account_revision":"1","rules":[]}`, 403)
			scan(nil)
			if got := readAsset("shared", "automatic"); got.Project != "shared" {
				t.Fatalf("page without tags reassigned an asset: %+v", got)
			}
			scan(map[string]string{"team": "ops"})
			if got := readAsset("data", "automatic"); got.Project != "data" || got.OwnershipSource != "tag_rule" ||
				readAsset("shared", "automatic").ID != "" || readAsset("finance", "manual").OwnershipSource != "manual" {
				t.Fatalf("new policy broke scope or manual ownership: %+v", got)
			}
		})
	}

	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	execBillingSummary(t, db, `UPDATE cmp_asset_tag_rules SET project_id='shared' WHERE (tenant_id,account_id)=('tenant','tc')`)
	args := []string{"tag-assignment-replace", "tenant", "finance", "tc", "3"}
	var output bytes.Buffer
	if err := commands.RunCloudAccountsClient(ctx, args, server.URL, summaryAdmin,
		strings.NewReader(`{"account_revision":"1","rules":[]}`), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var cleared inventory.TagAssignmentPolicy
	if err := json.Unmarshal(output.Bytes(), &cleared); err != nil || cleared.Revision != 4 || len(cleared.Rules) != 0 {
		t.Fatalf("CLI did not clear the current rule set: %+v %v", cleared, err)
	}
	var audited int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_project_audit
		WHERE (tenant_id,project_id,action)=('tenant','finance','publish_tag_assignment')`).Scan(&audited); err != nil || audited != 4 {
		t.Fatalf("unexpected assignment audit count: %d %v", audited, err)
	}
	scope := inventory.TagPolicyScope{Tenant: "tenant", Project: "finance"}
	save := func(value string) error {
		_, err := store.ReplaceTagAssignmentPolicy(ctx, summaryAdmin, scope, "tc", cleared.Revision, inventory.TagAssignmentInput{
			AccountRevision: 1, Rules: []inventory.TagAssignmentRule{{Key: "team", Value: value, TargetProject: "finance"}},
		})
		return err
	}
	execBillingSummary(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT fixture_tag_audit_fail
		CHECK (action<>'publish_tag_assignment') NOT VALID`)
	if err := save("failed-audit"); err == nil {
		t.Fatal("a failed audit allowed publishing tag rules")
	}
	execBillingSummary(t, db, `ALTER TABLE cmp_project_audit DROP CONSTRAINT fixture_tag_audit_fail`)
	results := make(chan error, 2)
	for _, value := range []string{"first", "second"} {
		go func() { results <- save(value) }()
	}
	first, second := <-results, <-results
	if second == nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, identity.ErrAccountStale) {
		t.Fatalf("only one write could use the version restored after rollback: %v %v", first, second)
	}
}
