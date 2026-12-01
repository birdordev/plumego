package cloudtest

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
)

const constraintProject = "/v1/tenants/tenant/projects/source"

func TestAcceptanceManagementTakeoverConstraint(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	verifyModeFixture(t, db, "tc")
	accountInventoryCall(t, api, accountSourcePath+"/tc", inventoryAdminToken, `{"action":"enable-write"}`, 200)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,'ap-guangzhou',kind,credential_revision,now() FROM cmp_cloud_accounts
		CROSS JOIN (VALUES ('cache-instance'),('instance')) AS kinds(kind) WHERE (tenant_id,account_id)=('tenant','tc');
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,cache_instance)
		SELECT s.scope_id,v.id,'cache-fixture','available',generation,
			CASE WHEN s.kind='cache-instance' THEN '{"product":"tencent-redis","engine":"redis"}'::jsonb END
		FROM cmp_inventory_scopes AS s JOIN (VALUES ('cache-instance','cache-a'),('cache-instance','cache-b'),
			('instance','ins-takeover')) AS v(kind,id) USING(kind) WHERE (s.tenant_id,s.account_id)=('tenant','tc');`)
	const query = "?account=tc&region=ap-guangzhou"
	const cacheA = constraintProject + "/assets/cache-instance/cache-a/management" + query
	const cacheB = constraintProject + "/assets/cache-instance/cache-b/management" + query
	const instance = constraintProject + "/assets/instances/ins-takeover/power-management" + query
	var initial inventory.ManagementMode
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", cacheA, inventoryAdminToken, "", "", 200), &initial)
	ownership := strconv.FormatInt(initial.OwnershipRevision, 10)
	assetMode := func(value string) string { return fmt.Sprintf(`{"mode":%q,"ownership_revision":%q}`, value, ownership) }
	instanceMode := func(coverage string) string {
		return fmt.Sprintf(`{"mode":"external","coverage":%q,"ownership_revision":%q}`, coverage, ownership)
	}
	for _, path := range []string{cacheA, cacheB} {
		scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"0"`, assetMode("external"), 200)
	}
	scheduleResponse(t, api, "PUT", instance, inventoryAdminToken, `"0"`, instanceMode("lifecycle"), 200)
	assertLegacyWriteRefused(t, db, `INSERT INTO cmp_asset_management_modes AS current (scope_id,external_id,mode)
		SELECT scope_id,external_id,'platform' FROM cmp_asset_management_modes WHERE external_id='cache-a'
		ON CONFLICT (scope_id,external_id) DO UPDATE SET mode=EXCLUDED.mode,revision=current.revision+1`)
	assertLegacyWriteRefused(t, db, `INSERT INTO cmp_instance_power_management AS current (scope_id,external_id,mode,coverage)
		SELECT scope_id,external_id,'external','power' FROM cmp_instance_power_management WHERE external_id='ins-takeover'
		ON CONFLICT (scope_id,external_id) DO UPDATE SET mode=EXCLUDED.mode,coverage=EXCLUDED.coverage,revision=current.revision+1`)
	assertLegacyWriteRefused(t, db, `DELETE FROM cmp_asset_management_modes WHERE external_id='cache-a'`)
	assertLegacyWriteRefused(t, db, `DELETE FROM cmp_instance_power_management WHERE external_id='ins-takeover'`)
	assertLegacyWriteRefused(t, db, `UPDATE cmp_asset_management_modes SET external_id='cache-b' WHERE external_id='cache-a'`)

	request := func(path, version, body string) string {
		t.Helper()
		var pending inventory.ManagementTakeover
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, "POST", managementTakeoverPath(path), inventoryAdminToken, version, body, 202), &pending)
		return pending.ID
	}
	review := func(path, id string, status int) {
		t.Helper()
		scheduleResponse(t, api, "PATCH", managementTakeoverPath(path), managementReviewerToken, "", fmt.Sprintf(`{"id":%q,"decision":"approve"}`, id), status)
	}
	assetProof := request(cacheA, `"1"`, assetMode("platform"))
	const rawRestore = `UPDATE cmp_asset_management_modes SET mode='platform',revision=revision+1,takeover_request_id=$1 WHERE external_id=$2`
	assertLegacyWriteRefused(t, db, rawRestore, assetProof, "cache-a")
	assertLegacyWriteRefused(t, db, rawRestore, assetProof, "cache-b")
	review(cacheA, assetProof, 200)
	verifyAppliedTakeover(t, db, assetProof, "cmp_asset_management_modes", "cache-a", 2)
	assertLegacyWriteRefused(t, db, rawRestore, assetProof, "cache-b")
	instanceProof := request(instance, `"1"`, instanceMode("power"))
	review(instance, instanceProof, 200)
	verifyAppliedTakeover(t, db, instanceProof, "cmp_instance_power_management", "ins-takeover", 2)

	requestPowerOperation(t, api, constraintProject+"/caches/rename", "constraint-unsettled", ownership,
		`{"account":"tc","region":"ap-guangzhou","asset_id":"cache-a","current_name":"cache-fixture","name":"next-cache"}`, 202)
	// 以旧版写法收紧策略，模拟此前已排队的操作。
	execFreshness(t, db, `UPDATE cmp_asset_management_modes SET mode='external',revision=revision+1 WHERE external_id='cache-a'`)
	assertLegacyWriteRefused(t, db, rawRestore, assetProof, "cache-a")
	blocked := request(cacheA, `"3"`, assetMode("platform"))
	review(cacheA, blocked, 409)
	var status string
	var applied sql.NullInt64
	if err := db.QueryRowContext(t.Context(), `SELECT status,applied_revision FROM cmp_asset_management_takeovers WHERE request_id=$1`, blocked).
		Scan(&status, &applied); err != nil || status != "pending" || applied.Valid {
		t.Fatalf("failed takeover left a decision or proof committed: %q %+v %v", status, applied, err)
	}
}

func assertLegacyWriteRefused(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), statement, args...)
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || violation.Code != "23514" || violation.ConstraintName != "cmp_enforce_management_takeover" {
		t.Fatalf("unauthorized management write was not rejected by the takeover constraint: %v", err)
	}
}

func verifyAppliedTakeover(t *testing.T, db *sql.DB, id, table, asset string, revision int64) {
	t.Helper()
	var applied, actual int64
	var proof string
	err := db.QueryRowContext(t.Context(), `SELECT r.applied_revision,m.revision,m.takeover_request_id FROM cmp_asset_management_takeovers AS r
		JOIN `+table+` AS m ON (r.scope_id,r.external_id)=(m.scope_id,m.external_id)
		WHERE r.request_id=$1 AND r.external_id=$2 AND r.status='approved'`, id, asset).Scan(&applied, &actual, &proof)
	if err != nil || applied != revision || actual != revision || proof != id {
		t.Fatalf("takeover proof does not match the applied revision: %d %d %q %v", applied, actual, proof, err)
	}
}

func TestAcceptanceTakeoverConstraintMigration(t *testing.T) {
	db := dbtest.Open(t)
	execFreshness(t, db, `CREATE TABLE cmp_asset_management_takeovers (
		request_id text PRIMARY KEY,scope_id bigint,external_id text,mode_revision bigint,mode text,coverage text,status text);
		CREATE TABLE cmp_asset_management_modes (scope_id bigint,external_id text,mode text,revision bigint);
		CREATE TABLE cmp_instance_power_management (scope_id bigint,external_id text,mode text,coverage text,revision bigint);
		INSERT INTO cmp_asset_management_takeovers VALUES
			('approved',1,'cache-a',4,'platform','','approved'),('pending',1,'cache-a',4,'platform','','pending');
		INSERT INTO cmp_asset_management_modes VALUES (1,'cache-a','external',4);`)
	if err := dbschema.Apply(t.Context(), db, inventory.TakeoverConstraintMigration); err != nil {
		t.Fatal(err)
	}
	var approved int64
	var pending sql.NullInt64
	if err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT applied_revision FROM cmp_asset_management_takeovers WHERE request_id='approved'),
		(SELECT applied_revision FROM cmp_asset_management_takeovers WHERE request_id='pending')`).Scan(&approved, &pending); err != nil || approved != 5 || pending.Valid {
		t.Fatalf("migration did not preserve the distinction between applied and pending requests: %d %+v %v", approved, pending, err)
	}
	assertLegacyWriteRefused(t, db, `UPDATE cmp_asset_management_modes SET mode='platform',revision=5,takeover_request_id='approved'`)
}
