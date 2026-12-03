package cloudtest

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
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

			scan := func(remote string) {
				t.Helper()
				claim, err := store.Claim(ctx, inventory.Key{Tenant: "tenant", Account: tc.account, Region: tc.region, Kind: provider.Instance}, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				tags := map[string]string{"team": "shared"}
				_, done, err := store.ScanPage(ctx, claim, managedDiscovery(func(context.Context, string) (provider.Page, error) {
					return provider.Page{Objects: []provider.Object{{ID: "assignee", RemoteProject: remote, Tags: tags},
						{ID: "manual", RemoteProject: remote, Tags: tags}, {ID: "no-evidence", Tags: tags}}}, nil
				}))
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
			scan(tc.remote)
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
			scan("")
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
			scan(tc.remote)
			if got := asset("shared", "assignee"); got.OwnershipSource != "tag_rule" || got.OwnershipRevision <= mapped.OwnershipRevision ||
				asset("finance", "manual").OwnershipSource != "manual" {
				t.Fatalf("clear did not retain tag fallback or explicit ownership: %+v", got)
			}
		})
	}
}
