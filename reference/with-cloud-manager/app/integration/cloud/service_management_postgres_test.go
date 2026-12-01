package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const serviceManagementProject = "/v1/tenants/tenant/projects/source"

type serviceManagementFixture struct {
	account, region, databaseID, bucketID, cacheProduct, recoveryPlacement string
}

func TestAcceptanceServiceManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	const reviewer = "fixture-service-management-reviewer-token"
	hash := sha256.Sum256([]byte(reviewer))
	execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','service-reviewer','service','fixture','service-reviewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','source','service-reviewer','approver');`)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','service-reviewer',now()+interval '10 minutes')`, hash[:])
	for _, fixture := range []serviceManagementFixture{
		{"tc", "ap-guangzhou", "cdb-policy", "policy-bucket-1000000001@2026-01-01T00:00:00Z", provider.TencentRedis,
			`"vpc_id":"vpc-policy","subnet_id":"subnet-policy","security_group_id":"sg-policy","zone":"ap-guangzhou-1","flavor":"UNIVERSAL","storage_type":"local_ssd","storage_gib":20,"cpu":2,"memory_mib":1024`},
		{"ali", "cn-hangzhou", "rm-policy", "policy-bucket@2026-01-01T00:00:00Z", provider.AlibabaTair,
			`"vpc_id":"vpc-policy","subnet_id":"vsw-policy","zone":"cn-hangzhou-a","flavor":"standard","storage_type":"cloud_essd","storage_gib":20`},
		{"hw", "cn-north-4", "1234567890abcdef1234567890abcdefin01", "policy-bucket@2026-01-01T00:00:00Z", provider.HuaweiDCS,
			`"vpc_id":"12345678-1234-1234-1234-123456789001","subnet_id":"12345678-1234-1234-1234-123456789002","security_group_id":"12345678-1234-1234-1234-123456789003","zone":"cn-north-4a","flavor":"standard","storage_type":"CLOUDSSD","storage_gib":20`},
	} {
		t.Run(fixture.account, func(t *testing.T) {
			fixture.seed(t, db, api)
			revision := fixture.setModes(t, api, server)
			cacheRename := fixture.verifyRestrictedWrites(t, api, revision)
			cache := fixture.target("cache-instance", "cache-policy", fixture.region)
			platform := fmt.Sprintf(`{"mode":"platform","ownership_revision":%q}`, revision)
			approveManagementChange(t, api, cache, `"1"`, platform)
			response := requestPowerOperation(t, api, serviceManagementProject+"/caches/rename", "admitted-"+fixture.account, revision, cacheRename, 202)
			observe := fmt.Sprintf(`{"mode":"observe","ownership_revision":%q}`, revision)
			scheduleResponse(t, api, "PUT", cache, inventoryAdminToken, `"2"`, observe, 409)
			if fixture.account == "tc" {
				var op operations.Operation
				testsupport.DecodeProjectData(t, response, &op)
				verifyRestrictedServiceDispatch(t, db, op.ID, reviewer)
			}
			var count int
			err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
				WHERE account_id=$1 AND action='set-service-management'`, fixture.account).Scan(&count)
			if err != nil || count != 5 {
				t.Fatalf("unexpected service management audit: %d %v", count, err)
			}
		})
	}
}

func (f serviceManagementFixture) seed(t *testing.T, db *sql.DB, api http.Handler) {
	t.Helper()
	verifyModeFixture(t, db, f.account)
	accountInventoryCall(t, api, accountSourcePath+"/"+f.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,CASE kind WHEN 'object-bucket' THEN 'global' ELSE $2 END,kind,credential_revision,now()
		FROM cmp_cloud_accounts CROSS JOIN (VALUES ('database-instance'),('cache-instance'),('object-bucket'),('kubernetes-cluster')) AS assets(kind)
		WHERE (tenant_id,account_id)=('tenant',$1)`, f.account, f.region)
	execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,cache_instance)
		SELECT scope_id,CASE kind WHEN 'database-instance' THEN $2 WHEN 'object-bucket' THEN $3
			WHEN 'cache-instance' THEN 'cache-policy' ELSE 'cluster-policy' END,'original-name','available',generation,
			CASE WHEN kind='cache-instance' THEN jsonb_build_object('product',$4::text,'engine','redis') END
		FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant',$1)`, f.account, f.databaseID, f.bucketID, f.cacheProduct)
}

func (f serviceManagementFixture) target(kind, id, region string) string {
	return serviceManagementProject + "/assets/" + kind + "/" + url.PathEscape(id) + "/management?" + url.Values{
		"account": {f.account}, "region": {region},
	}.Encode()
}

func (f serviceManagementFixture) setModes(t *testing.T, api http.Handler, server *httptest.Server) string {
	t.Helper()
	cache := f.target("cache-instance", "cache-policy", f.region)
	bucket := f.target("object-bucket", f.bucketID, "global")
	var initial inventory.ManagementMode
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", cache, inventoryViewerToken, "", "", 200), &initial)
	if initial.Mode != "account" || initial.Revision != 0 {
		t.Fatalf("unexpected inherited mode: %+v", initial)
	}
	revision := strconv.FormatInt(initial.OwnershipRevision, 10)
	mode := fmt.Sprintf(`{"mode":"external","ownership_revision":%q}`, revision)
	listed := scheduleResponse(t, api, "GET", serviceManagementProject+"/assets?account="+f.account, inventoryViewerToken, "", "", 200)
	var assets inventory.Assets
	testsupport.DecodeProjectData(t, listed, &assets)
	if len(assets.Items) != 4 {
		t.Fatalf("unexpected inventory count: %d", len(assets.Items))
	}
	for _, asset := range assets.Items {
		if asset.ManagementClass != "service" {
			t.Fatalf("missing console management class for %s: %q", asset.Kind, asset.ManagementClass)
		}
	}
	scheduleResponse(t, api, "GET", f.target("object-bucket", f.bucketID, f.region), inventoryViewerToken, "", "", 400)
	scheduleResponse(t, api, "GET", f.target("instance", "any", f.region), inventoryViewerToken, "", "", 400)
	scheduleResponse(t, api, "GET", strings.Replace(bucket, "/source/", "/dest/", 1), inventoryAdminToken, "", "", 403)
	scheduleResponse(t, api, "PUT", cache, inventoryViewerToken, `"0"`, mode, 403)
	for _, target := range []string{cache, f.target("database-instance", f.databaseID, f.region), f.target("kubernetes-cluster", "cluster-policy", f.region)} {
		scheduleResponse(t, api, "PUT", target, inventoryAdminToken, `"0"`, mode, 200)
	}
	var out bytes.Buffer
	if err := commands.RunAssetManagementClient(t.Context(), []string{"management-set", "tenant", "source", f.account, "global", "object-bucket", f.bucketID, "0"},
		server.URL, inventoryAdminToken, strings.NewReader(strings.Replace(mode, "external", "observe", 1)), &out, server.Client().Transport); err != nil ||
		!strings.Contains(out.String(), `"mode":"observe"`) {
		t.Fatalf("set bucket management through CLI: %v %s", err, out.String())
	}
	scheduleResponse(t, api, "PUT", bucket, inventoryAdminToken, `"0"`, mode, 412)
	return revision
}

func (f serviceManagementFixture) verifyRestrictedWrites(t *testing.T, api http.Handler, revision string) string {
	t.Helper()
	regional := fmt.Sprintf(`"account":%q,"region":%q`, f.account, f.region)
	bucket := fmt.Sprintf(`"account":%q,"asset_id":%q`, f.account, f.bucketID)
	rename := `,"current_name":"original-name","name":"renamed_service"`
	cache := `{` + regional + `,"asset_id":"cache-policy"` + rename + `}`
	for _, operation := range []struct{ path, key, body string }{
		{"/caches/rename", "rename-cache", cache},
		{"/databases/rename", "rename-db", fmt.Sprintf(`{%s,"asset_id":%q%s}`, regional, f.databaseID, rename)},
		{"/databases/recover", "recover-db", fmt.Sprintf(`{%s,"source_id":%q,"name":"restore_target","restore_time":"2026-01-01T00:00:01Z","observed_at":"2026-01-01T00:00:02Z",%s}`, regional, f.databaseID, f.recoveryPlacement)},
		{"/object-buckets/versioning", "bucket-versioning", `{` + bucket + `,"current_state":"disabled","target_state":"enabled"}`},
		{"/object-buckets/encryption", "bucket-encryption", `{` + bucket + `}`},
		{"/kubernetes-workloads/scale", "scale", `{` + regional + `,"asset_id":"cluster-policy","snapshot":"1","uid":"10000000-0000-4000-8000-000000000001","kind":"Deployment","namespace":"default","name":"api","replicas":2}`},
	} {
		requestPowerOperation(t, api, serviceManagementProject+operation.path, operation.key+"-"+f.account, revision, operation.body, 409)
	}
	return cache
}

func verifyRestrictedServiceDispatch(t *testing.T, db *sql.DB, id, reviewer string) {
	t.Helper()
	// 模拟旧版受理与审批绕过管理策略后留下的队列。
	setMode := func(mode string) {
		dbtest.LegacyManagementMutation(t, db, "cmp_asset_management_modes", `UPDATE cmp_asset_management_modes SET mode=$2 WHERE (scope_id,external_id)=(
			SELECT scope_id,external_id FROM cmp_instance_operations WHERE operation_id=$1)`, id, mode)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "source"}
	approve := operations.Approval{Decision: "approve"}
	setMode("external")
	if _, err := store.Approve(t.Context(), reviewer, scope, id, approve); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("old service request bypassed approval protection: %v", err)
	}
	setMode("platform")
	if _, err := store.Approve(t.Context(), reviewer, scope, id, approve); err != nil {
		t.Fatal(err)
	}
	setMode("observe")
	assertManagedDispatchBlocked(t, db, id)
}
