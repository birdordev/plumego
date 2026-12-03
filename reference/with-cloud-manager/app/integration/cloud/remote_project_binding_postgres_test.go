package cloudtest

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceRemoteProjectBindings(t *testing.T) {
	db, api := setupBillingSummary(t)
	ctx := t.Context()
	store := inventory.NewStore(db)
	execBillingSummary(t, db, `INSERT INTO cmp_projects VALUES ('tenant','data'),('tenant','private');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES
			('tenant','data','admin','admin'),('tenant','private','admin','admin');
		INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES
			('tenant','ali','shared'),('tenant','hw','shared'),('tenant','tc','data'),('tenant','ali','data'),('tenant','hw','data');`)
	for _, tc := range []struct{ account, region, vendor, remote string }{
		{"tc", "ap-guangzhou", provider.TencentCVM, "0"},
		{"ali", "cn-hangzhou", provider.AlibabaECS, "rg-assetGroup"},
		{"hw", "cn-north-4", provider.HuaweiECS, "abcdefabcdefabcdefabcdefabcdefab"},
	} {
		t.Run(tc.account, func(t *testing.T) {
			endpoint := projectBudgetRoot + "/cloud-accounts/" + tc.account + "/tag-assignment"
			current := inventory.TagAssignmentPolicy{}
			const legacy = `{"account_revision":"1","rules":[{"key":"team","value":"shared","target_project":"shared"}]}`
			update := func(bindings string, status int) {
				t.Helper()
				body := legacy
				if bindings != "" {
					body = body[:len(body)-1] + `,"remote_project_bindings":` + bindings + `}`
				}
				response := scheduleResponse(t, api, "PUT", endpoint, summaryAdmin, strconv.Quote(strconv.FormatInt(current.Revision, 10)), body, status)
				if status == 200 {
					testsupport.DecodeProjectData(t, response, &current)
				}
			}
			binding := func(id, target string) string {
				return fmt.Sprintf(`{"remote_project":%q,"target_project":%q}`, id, target)
			}
			update("["+binding("invalid", "data")+"]", 400)
			update("["+binding(tc.remote, "private")+"]", 403)
			update("["+binding(tc.remote, "data")+","+binding(tc.remote, "shared")+"]", 400)
			update("["+binding(tc.remote, "data")+"]", 200)
			if current.Revision != 2 || current.RemoteKind != provider.RemoteProjectKind(tc.vendor) || len(current.Bindings) != 1 {
				t.Fatalf("remote binding not published with tag rules: %+v", current)
			}
			update("", 200)
			if current.Revision != 2 || len(current.Bindings) != 1 {
				t.Fatalf("legacy client modified the binding: %+v", current)
			}

			scan := func(remote string, injectAuditFailure bool) {
				t.Helper()
				claim, err := store.Claim(ctx, inventory.Key{Tenant: "tenant", Account: tc.account, Region: tc.region, Kind: provider.Instance}, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				tags := map[string]string{"team": "shared"}
				discovery := managedDiscovery(func(context.Context, string) (provider.Page, error) {
					return provider.Page{Objects: []provider.Object{{ID: "assignee", RemoteProject: remote, Tags: tags},
						{ID: "manual", RemoteProject: remote, Tags: tags}, {ID: "no-evidence", Tags: tags}}}, nil
				})
				if injectAuditFailure {
					execBillingSummary(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT fixture_assignment_audit_reject
						CHECK (action<>'reconcile_asset_assignment') NOT VALID`)
					if _, done, err := store.ScanPage(ctx, claim, discovery); err == nil || done {
						t.Fatal("inventory page committed without assignment audit")
					}
					var objects int
					if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_inventory_objects JOIN cmp_inventory_scopes USING (scope_id)
						WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account).Scan(&objects); err != nil || objects != 0 {
						t.Fatalf("failed audit left %d inventory objects, err=%v", objects, err)
					}
					execBillingSummary(t, db, `ALTER TABLE cmp_project_audit DROP CONSTRAINT fixture_assignment_audit_reject`)
				}
				_, done, err := store.ScanPage(ctx, claim, discovery)
				if err != nil || !done {
					t.Fatalf("scan did not complete: %v %v", done, err)
				}
			}
			asset := func(project, id string) inventory.Asset {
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
			scan(tc.remote, tc.account == "tc")
			assertAssignmentAudit(t, api, "finance", tc.account, "no-evidence", 1, 2, "assignment_pending")
			assertAssignmentAudit(t, api, "data", tc.account, "assignee", 1, 2, "assignment_remote_project")
			assertAssignmentAudit(t, api, "shared", tc.account, "assignee", 0, 0, "")
			assertAssignmentAudit(t, api, "private", tc.account, "assignee", 0, 0, "")
			mapped := asset("data", "assignee")
			if mapped.OwnershipSource != "remote_project" || asset("shared", "assignee").ID != "" || asset("finance", "assignee").ID != "" ||
				asset("finance", "no-evidence").OwnershipSource != "pending" || asset("shared", "no-evidence").ID != "" {
				t.Fatalf("precedence or isolation failed: %+v", mapped)
			}
			manual := asset("data", "manual")
			if _, err := store.TransferOwnership(ctx, summaryAdmin, identity.Scope{Tenant: "tenant", Project: "data"},
				manual.OwnershipRevision, inventory.OwnershipTransfer{Account: tc.account, Region: tc.region, AssetID: "manual",
					Kind: provider.Instance, TargetProject: "finance"}); err != nil {
				t.Fatal(err)
			}
			scan("", false)
			assertAssignmentAudit(t, api, "data", tc.account, "assignee", 1, 2, "assignment_remote_project")
			if got := asset("data", "assignee"); got.OwnershipRevision != mapped.OwnershipRevision || got.OwnershipSource != "remote_project" {
				t.Fatalf("missing project observation changed the proven binding: %+v", got)
			}
			execBillingSummary(t, db, `DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,account_id,project_id)=('tenant',$1,'data')`, tc.account)
			if got := asset("finance", "assignee"); got.OwnershipSource != "pending" || asset("shared", "assignee").ID != "" || asset("data", "assignee").ID != "" {
				t.Fatalf("revoked share fell back to a secondary assignment: %+v", got)
			}
			update("[]", 200)
			if len(current.Bindings) != 0 || current.Revision != 3 {
				t.Fatalf("explicit empty set did not remove bindings: %+v", current)
			}
			scan(tc.remote, false)
			assertAssignmentAudit(t, api, "shared", tc.account, "assignee", 1, 3, "assignment_tag_rule")
			assertAssignmentAudit(t, api, "data", tc.account, "assignee", 1, 2, "assignment_remote_project")
			if got := asset("shared", "assignee"); got.OwnershipSource != "tag_rule" || got.OwnershipRevision <= mapped.OwnershipRevision ||
				asset("finance", "manual").OwnershipSource != "manual" {
				t.Fatalf("clear did not retain tag fallback or explicit ownership: %+v", got)
			}
			execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant',$1,'data')`, tc.account)
			update("["+binding(tc.remote, "data")+"]", 200)
			scan(tc.remote, false)
			assertAssignmentAudit(t, api, "shared", tc.account, "assignee", 2, 4, "assignment_ended")
			assertAssignmentAudit(t, api, "data", tc.account, "assignee", 2, 4, "assignment_remote_project")
			assertAssignmentAudit(t, api, "data", tc.account, "manual", 2, 0, "")
			if tc.account == "tc" {
				assertAssignmentAuditCLI(t, api)
			}
		})
	}
}

func assertAssignmentAudit(t *testing.T, handler http.Handler, project, account, asset string, count int, revision int64, outcome string) {
	t.Helper()
	path := "/v1/tenants/tenant/projects/" + project + "/audit?category=ownership&account=" + account + "&subject_id=" + asset
	response := scheduleResponse(t, handler, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK)
	var page audit.Page
	testsupport.DecodeProjectData(t, response, &page)
	if len(page.Items) != count {
		t.Fatalf("assignment history for %s/%s/%s: %+v", project, account, asset, page.Items)
	}
	if outcome == "" {
		return
	}
	last := page.Items[0]
	if last.Outcome != outcome || last.Revision != revision || last.Action != "reconcile_asset_assignment" || last.Actor != "" || last.RelatedProject != "" {
		t.Fatalf("unexpected assignment audit in project %s: %+v", project, last)
	}
}

func assertAssignmentAuditCLI(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"export", "tenant", "shared", "--category", "ownership", "--account", "tc", "--subject-id", "assignee"}
	if err := commands.RunAuditClient(t.Context(), args, server.URL, summaryAdmin, &output, server.Client().Transport); err != nil ||
		!bytes.Contains(output.Bytes(), []byte("assignment_ended")) || !bytes.Contains(output.Bytes(), []byte("assignment_tag_rule")) {
		t.Fatalf("assignment audit export: %v, %s", err, &output)
	}
}
