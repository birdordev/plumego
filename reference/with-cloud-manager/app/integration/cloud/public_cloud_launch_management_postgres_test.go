package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudLaunchManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	execFreshness(t, db, `INSERT INTO cmp_instance_approval_rules VALUES ('tenant','source','create') ON CONFLICT DO NOTHING`)
	for _, target := range []struct{ account, region string }{{"tc", "ap-guangzhou"}, {"ali", "cn-hangzhou"}, {"hw", "cn-north-4"}} {
		t.Run(target.account, func(t *testing.T) {
			verifyLaunchNetworkManagement(t, db, api, target.account, target.region)
		})
	}
}

func verifyLaunchNetworkManagement(t *testing.T, db *sql.DB, api http.Handler, account, region string) {
	t.Helper()
	const project = "/v1/tenants/tenant/projects/source"
	const catalog = project + "/service-catalog"
	id := "launch-" + account
	input := operations.CreateInput{Account: account, Region: region, InstanceSpec: provider.InstanceSpec{
		Name: "network-launch", ImageID: "launch-image", Size: "fixture-small", NetworkID: "launch-subnet", SecurityGroup: "launch-group",
	}}
	seedLaunchNetworkAssets(t, db, api, input)
	query := "?" + (url.Values{"account": {account}, "region": {region}}).Encode()
	subnet := project + "/assets/network-resources/subnet/" + input.NetworkID + "/management" + query
	group := project + "/assets/network-resources/security-group/" + input.SecurityGroup + "/management" + query
	read := func(path string) inventory.ManagementMode {
		t.Helper()
		var result inventory.ManagementMode
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, inventoryAdminToken, "", "", http.StatusOK), &result)
		return result
	}
	write := func(path, tag, mode string, ownership int64, want int) {
		t.Helper()
		workloadScaleHTTP(t, api, http.MethodPut, path, inventoryAdminToken, "", tag,
			inventory.ManagementModeInput{Mode: mode, OwnershipRevision: ownership}, want)
	}
	launch := operations.CatalogLaunch{Version: 1, Name: input.Name}
	template := operations.CatalogCreate{ID: id, CatalogSpec: operations.CatalogSpec{Title: "Network launch", Account: account, Region: region,
		ImageID: input.ImageID, Size: input.Size, NetworkID: input.NetworkID, SecurityGroup: input.SecurityGroup}}
	submit := func(path, key string, body any, want int) operations.Operation {
		t.Helper()
		response := workloadScaleHTTP(t, api, http.MethodPost, path, inventoryAdminToken, key, "", body, want)
		var operation operations.Operation
		if want == http.StatusAccepted {
			testsupport.DecodeProjectData(t, response, &operation)
		}
		return operation
	}
	decision := func(op operations.Operation, vote string, want int) {
		t.Helper()
		workloadScaleHTTP(t, api, http.MethodPost, project+"/operations/"+op.ID+"/approval", managementReviewerToken, "", "",
			operations.Approval{Decision: vote}, want)
	}

	subnetOwner, groupOwner := read(subnet).OwnershipRevision, read(group).OwnershipRevision
	if account == "tc" {
		verifyConcurrentLaunchRestriction(t, db, api, input)
	} else {
		write(subnet, `"0"`, "external", subnetOwner, http.StatusOK)
	}
	submit(project+"/instances", id+"-subnet", input, http.StatusForbidden)
	submit(catalog, "", template, http.StatusForbidden)
	approveManagementChange(t, api, subnet, `"1"`, `{"mode":"platform","ownership_revision":`+strconv.Quote(strconv.FormatInt(subnetOwner, 10))+`}`)
	submit(catalog, "", template, http.StatusCreated)
	write(group, `"0"`, "observe", groupOwner, http.StatusOK)
	submit(project+"/instances", id+"-group", input, http.StatusForbidden)
	submit(catalog+"/"+id+"/launch", id+"-catalog", launch, http.StatusForbidden)
	approveManagementChange(t, api, group, `"1"`, `{"mode":"platform","ownership_revision":`+strconv.Quote(strconv.FormatInt(groupOwner, 10))+`}`)

	fromCatalog := submit(catalog+"/"+id+"/launch", id+"-catalog", launch, http.StatusAccepted)
	direct := submit(project+"/instances", id+"-direct", input, http.StatusAccepted)
	if fromCatalog.CatalogTemplate != id || fromCatalog.CatalogVersion != launch.Version ||
		fromCatalog.Status != "awaiting_approval" || direct.Status != "awaiting_approval" {
		t.Fatalf("unexpected creation receipts: catalog=%+v direct=%+v", fromCatalog, direct)
	}
	write(subnet, `"2"`, "external", subnetOwner, http.StatusConflict)
	write(group, `"2"`, "external", groupOwner, http.StatusConflict)
	decision(direct, "approve", http.StatusOK)
	// 模拟旧部署在未结实例操作期间提交网络模式变更。
	dbtest.LegacyLaunchNetworkMutation(t, db, `UPDATE cmp_asset_management_modes AS m SET mode='external',revision=revision+1
		FROM cmp_inventory_scopes AS s WHERE m.scope_id=s.scope_id AND (s.tenant_id,s.account_id,s.region,s.kind,m.external_id)=
		('tenant',$1,$2,'security-group',$3)`, account, region, input.SecurityGroup)
	decision(fromCatalog, "approve", http.StatusForbidden)
	decision(fromCatalog, "reject", http.StatusOK)
	assertManagedDispatchBlocked(t, db, direct.ID)
	write(group, `"3"`, "observe", groupOwner, http.StatusOK)
	write(subnet, `"2"`, "external", subnetOwner, http.StatusOK)
	if replay := submit(catalog+"/"+id+"/launch", id+"-catalog", launch, http.StatusAccepted); replay.ID != fromCatalog.ID || replay.Status != "failed" {
		t.Fatalf("restricted network lost the original receipt: %+v", replay)
	}
}

func verifyConcurrentLaunchRestriction(t *testing.T, db *sql.DB, api http.Handler, input operations.CreateInput) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var scopeID int64
	var blocker int
	if err := tx.QueryRowContext(ctx, `SELECT s.scope_id,pg_backend_pid() FROM cmp_inventory_scopes AS s
		JOIN cmp_inventory_objects AS o USING(scope_id) WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=
		('tenant',$1,$2,'subnet',$3) FOR UPDATE OF o`, input.Account, input.Region, input.NetworkID).Scan(&scopeID, &blocker); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_asset_management_modes(scope_id,external_id,mode)
		VALUES ($1,$2,'external')`, scopeID, input.NetworkID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/tenants/tenant/projects/source/instances", workloadScaleBody(t, input))
	request.Header.Set("Authorization", "Bearer "+inventoryAdminToken)
	request.Header.Set("Idempotency-Key", "concurrent-subnet-restriction")
	request.Header.Set("Content-Type", "application/json")
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		api.ServeHTTP(response, request)
		done <- response
	}()
	pitrWait(t, "instance admission to wait on the subnet row lock", func(ctx context.Context) (bool, error) {
		var waiting bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&waiting)
		return waiting, err
	})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-done:
		if response.Code != http.StatusForbidden {
			t.Fatalf("admission used a stale policy snapshot: %d %s", response.Code, response.Body)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func seedLaunchNetworkAssets(t *testing.T, db *sql.DB, api http.Handler, input operations.CreateInput) {
	t.Helper()
	verifyModeFixture(t, db, input.Account)
	accountInventoryCall(t, api, accountSourcePath+"/"+input.Account, inventoryAdminToken, `{"action":"enable-write"}`, http.StatusOK)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,$2,kind,credential_revision,now() FROM cmp_cloud_accounts
		CROSS JOIN (VALUES ('image'),('subnet'),('security-group')) AS wanted(kind)
		WHERE (tenant_id,account_id)=('tenant',$1)`, input.Account, input.Region)
	execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links)
		SELECT scope_id,asset,asset,'available',generation,CASE WHEN kind='image' THEN '[]'::jsonb
			ELSE '[{"kind":"network","id":"launch-vpc","relation":"in_network"}]'::jsonb END
		FROM cmp_inventory_scopes JOIN (VALUES ('image',$3::text),('subnet',$4),('security-group',$5)) AS wanted(kind,asset) USING(kind)
		WHERE (tenant_id,account_id,region)=('tenant',$1,$2)`, input.Account, input.Region, input.ImageID, input.NetworkID, input.SecurityGroup)
	execFreshness(t, db, `INSERT INTO cmp_instance_offerings VALUES ('tenant',$1,$2,$3)`, input.Account, input.Region, input.Size)
}
