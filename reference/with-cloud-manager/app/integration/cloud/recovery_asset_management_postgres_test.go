package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

const recoveryManagementProject = "/v1/tenants/tenant/projects/source"

type recoveryManagementFixture struct {
	account, region, destAccount, destRegion string
	instance, volume, snapshot, image        string
	class, zone, diskType                    string
}

func TestAcceptanceRecoveryAssetManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	const reviewer = "fixture-recovery-management-reviewer-token"
	hash := sha256.Sum256([]byte(reviewer))
	execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','recovery-reviewer','service','fixture','recovery-reviewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','source','recovery-reviewer','approver');
		INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('tenant','hw-target','source','huawei-ecs','fixture/ref/hw-target','fixture-mode:hw-target','write_enabled');`)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','recovery-reviewer',now()+interval '10 minutes')`, hash[:])
	for _, f := range []recoveryManagementFixture{
		{"tc", "ap-guangzhou", "tc", "ap-shanghai", "ins-fixture", "disk-fixture", "snap-fixture", "img-fixture", "PRIVATE_SNAPSHOT", "ap-guangzhou-2", "CLOUD_SSD"},
		{"ali", "cn-hangzhou", "ali", "cn-shanghai", "i-fixture", "d-fixture", "s-fixture", "m-fixture", "standard", "cn-hangzhou-g", "cloud_essd"},
		{"hw", "cn-north-4", "hw-target", "cn-east-3", "10000000-0000-4000-8000-000000000001", "20000000-0000-4000-8000-000000000002", "30000000-0000-4000-8000-000000000003", "40000000-0000-4000-8000-000000000004", "standard", "cn-north-4a", "GPSSD"},
	} {
		t.Run(f.account, func(t *testing.T) {
			f.seed(t, db, api)
			f.verifyManagement(t, db, api, server, reviewer)
		})
	}
}

func (f recoveryManagementFixture) seed(t *testing.T, db *sql.DB, api http.Handler) {
	t.Helper()
	verifyModeFixture(t, db, f.account)
	accountInventoryCall(t, api, accountSourcePath+"/"+f.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,$2,kind,credential_revision,now()
		FROM cmp_cloud_accounts CROSS JOIN (VALUES ('instance'),('volume'),('snapshot'),('image')) AS catalog(kind)
		WHERE (tenant_id,account_id)=('tenant',$1)`, f.account, f.region)
	execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links,snapshot)
		SELECT scope_id,CASE kind WHEN 'instance' THEN $2 WHEN 'volume' THEN $3 WHEN 'snapshot' THEN $4 ELSE $5 END,
			'fixture','available',generation,CASE WHEN kind='snapshot' THEN
			jsonb_build_array(jsonb_build_object('kind','volume','id',$3::text,'relation','snapshot_of')) ELSE '[]'::jsonb END,
			CASE WHEN kind='snapshot' THEN jsonb_build_object('class',$6::text) END
		FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant',$1)`, f.account, f.instance, f.volume, f.snapshot, f.image, f.class)
}

func (f recoveryManagementFixture) verifyManagement(t *testing.T, db *sql.DB, api http.Handler, server *httptest.Server, reviewer string) {
	t.Helper()
	query := "?account=" + f.account + "&region=" + f.region
	asset := recoveryManagementProject + "/assets/"
	snapshot, image := asset+"snapshot/"+f.snapshot+"/management"+query, asset+"image/"+f.image+"/management"+query
	disk, instance := asset+"volume/"+f.volume+"/management"+query, asset+"instances/"+f.instance+"/power-management"+query
	var initial inventory.ManagementMode
	read := scheduleResponse(t, api, "GET", snapshot, inventoryViewerToken, "", "", 200)
	testsupport.DecodeProjectData(t, read, &initial)
	if read.Header().Get("ETag") != `"0"` || initial.Mode != "account" || initial.OwnershipRevision < 1 {
		t.Fatalf("unexpected inherited snapshot mode: %+v", initial)
	}
	revision := strconv.FormatInt(initial.OwnershipRevision, 10)
	mode := func(value string) string { return fmt.Sprintf(`{"mode":%q,"ownership_revision":%q}`, value, revision) }
	lifecycle := strings.TrimSuffix(mode("external"), "}") + `,"coverage":"lifecycle"}`
	external, platform := mode("external"), mode("platform")
	scheduleResponse(t, api, "GET", strings.Replace(snapshot, "/source/", "/dest/", 1), inventoryAdminToken, "", "", 403)
	scheduleResponse(t, api, "PUT", snapshot, inventoryViewerToken, `"0"`, external, 403)
	scheduleResponse(t, api, "PUT", snapshot, inventoryAdminToken, `"0"`, external, 200)
	scheduleResponse(t, api, "PUT", snapshot, inventoryAdminToken, `"0"`, platform, 412)
	var out bytes.Buffer
	if err := commands.RunAssetManagementClient(t.Context(), []string{"management-set", "tenant", "source", f.account, f.region, "image", f.image, "0"},
		server.URL, inventoryAdminToken, strings.NewReader(mode("observe")), &out, server.Client().Transport); err != nil || !strings.Contains(out.String(), `"mode":"observe"`) {
		t.Fatalf("set image management through CLI: %v %s", err, out.String())
	}
	scheduleResponse(t, api, "PUT", disk, inventoryAdminToken, `"0"`, external, 200)
	scheduleResponse(t, api, "PUT", instance, inventoryAdminToken, `"0"`, lifecycle, 200)

	common := fmt.Sprintf(`"account":%q,"region":%q`, f.account, f.region)
	snapshotRef := fmt.Sprintf(`%s,"asset_id":%q,"volume_id":%q`, common, f.snapshot, f.volume)
	restore := fmt.Sprintf(`{%s,"name":"restored-volume","zone":%q,"disk_type":%q,"size_gib":40}`, snapshotRef, f.zone, f.diskType)
	copy := fmt.Sprintf(`{%s,"asset_id":%q,"destination_account":%q,"destination_region":%q,"name":"copied-image"}`, common, f.image, f.destAccount, f.destRegion)
	createSnapshot := fmt.Sprintf(`{%s,"volume_id":%q,"name":"managed-snapshot"}`, common, f.volume)
	createImage := fmt.Sprintf(`{%s,"instance_id":%q,"name":"managed-image"}`, common, f.instance)
	for _, op := range []struct{ path, key, body string }{
		{"/snapshots", "create-snap", createSnapshot},
		{"/snapshots/delete", "remove-snap", "{" + snapshotRef + "}"},
		{"/snapshots/rollback", "rollback-snap", "{" + snapshotRef + `,"confirm_overwrite":true}`},
		{"/snapshots/restore", "restore-snap", restore},
		{"/images", "create-image", createImage},
		{"/images/copy", "copy-image", copy},
		{"/images/delete", "remove-image", fmt.Sprintf(`{%s,"asset_id":%q}`, common, f.image)},
	} {
		requestPowerOperation(t, api, recoveryManagementProject+op.path, op.key+"-"+f.account, revision, op.body, 409)
	}
	approveManagementChange(t, api, snapshot, `"1"`, platform)
	admitted := requestPowerOperation(t, api, recoveryManagementProject+"/snapshots/restore", "restore-admit-"+f.account, revision, restore, 202)
	scheduleResponse(t, api, "PUT", snapshot, inventoryAdminToken, `"2"`, external, 409)
	approveManagementChange(t, api, image, `"1"`, platform)
	requestPowerOperation(t, api, recoveryManagementProject+"/images/copy", "copy-admit-"+f.account, revision, copy, 202)
	scheduleResponse(t, api, "PUT", image, inventoryAdminToken, `"2"`, external, 409)
	instancePowerOnly := strings.Replace(lifecycle, `"lifecycle"`, `"power"`, 1)
	approveManagementChange(t, api, instance, `"1"`, instancePowerOnly)
	requestPowerOperation(t, api, recoveryManagementProject+"/images", "image-admit-"+f.account, revision, createImage, 202)
	scheduleResponse(t, api, "PUT", instance, inventoryAdminToken, `"2"`, lifecycle, 409)
	if f.account == "tc" {
		var op operations.Operation
		testsupport.DecodeProjectData(t, admitted, &op)
		verifyRestrictedRestoreDispatch(t, db, op.ID, reviewer)
		approveManagementChange(t, api, disk, `"1"`, platform)
		requestPowerOperation(t, api, recoveryManagementProject+"/snapshots", "snapshot-admit-"+f.account, revision, createSnapshot, 202)
		scheduleResponse(t, api, "PUT", disk, inventoryAdminToken, `"2"`, external, 409)
	}
	var audited int
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
		WHERE account_id=$1 AND action='set-artifact-management'`, f.account).Scan(&audited)
	if err != nil || audited != 4 {
		t.Fatalf("unexpected artifact management audit: %d %v", audited, err)
	}
}

func verifyRestrictedRestoreDispatch(t *testing.T, db *sql.DB, id, reviewer string) {
	t.Helper()
	// 模拟旧版受理与审批绕过管理策略后留下的恢复操作。
	setMode := func(mode string) {
		dbtest.LegacyManagementMutation(t, db, "cmp_asset_management_modes", `UPDATE cmp_asset_management_modes SET mode=$2 WHERE (scope_id,external_id)=(
			SELECT restore_snapshot_scope_id,restore_snapshot_id FROM cmp_network_intents WHERE operation_id=$1)`, id, mode)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "source"}
	approve := operations.Approval{Decision: "approve"}
	setMode("external")
	if _, err := store.Approve(t.Context(), reviewer, scope, id, approve); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("old restore request bypassed approval protection: %v", err)
	}
	setMode("platform")
	if _, err := store.Approve(t.Context(), reviewer, scope, id, approve); err != nil {
		t.Fatal(err)
	}
	setMode("observe")
	assertManagedDispatchBlocked(t, db, id)
}
