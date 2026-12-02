package controller

import (
	"testing"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
)

func TestHybridReadBudgetMigrationPreservesPriorityCloudRules(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	for _, version := range []string{ReadBudgetMigration, dbschema.CloudReadBudgetMigration} {
		if err := dbschema.Apply(ctx, db, version); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_read_budgets(provider,api_class,min_interval_ms,next_at)
		VALUES ('tencent-cvm','identity',123,'2030-01-02T03:04:05Z');
		INSERT INTO cmp_cloud_read_budgets(provider,api_class,min_interval_ms,next_at)
		VALUES ('huawei-ecs','control-read',456,'2030-02-03T04:05:06Z')`); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(ctx, db, HybridReadBudgetMigration); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_read_budgets(provider,api_class,min_interval_ms)
		VALUES ('aws-ec2','identity',20), ('openstack','inventory',20);
		INSERT INTO cmp_cloud_read_budgets(provider,api_class,min_interval_ms)
		VALUES ('aws-ec2','identity',20), ('openstack','control-read',20)`); err != nil {
		t.Fatal(err)
	}
	var preserved bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_inventory_read_budgets
		WHERE provider='tencent-cvm' AND min_interval_ms=123 AND next_at='2030-01-02T03:04:05Z'
	) AND EXISTS (
		SELECT 1 FROM cmp_cloud_read_budgets
		WHERE provider='huawei-ecs' AND min_interval_ms=456 AND next_at='2030-02-03T04:05:06Z'
	)`).Scan(&preserved)
	if err != nil || !preserved {
		t.Fatalf("upgrade did not preserve rules and their active budgets: %t, %v", preserved, err)
	}
	if err := dbschema.Apply(ctx, db, SiteReadBudgetMigration); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_read_budgets(provider,api_class,min_interval_ms)
		VALUES ('vmware-vsphere','identity',20), ('redfish','inventory',20);
		INSERT INTO cmp_cloud_read_budgets(provider,api_class,min_interval_ms)
		VALUES ('vmware-vsphere','identity',20), ('redfish','control-read',20)`); err != nil {
		t.Fatal(err)
	}
	var legacy int
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM cmp_inventory_read_budgets WHERE provider IN ('aws-ec2','openstack','tencent-cvm')) +
		(SELECT count(*) FROM cmp_cloud_read_budgets WHERE provider IN ('aws-ec2','openstack','huawei-ecs'))`).Scan(&legacy)
	if err != nil || legacy != 6 {
		t.Fatalf("site upgrade did not preserve the previous rules: %d, %v", legacy, err)
	}
	for _, query := range []string{
		"INSERT INTO cmp_inventory_read_budgets(provider,api_class,min_interval_ms) VALUES ('unknown-cloud','inventory',20)",
		"INSERT INTO cmp_cloud_read_budgets(provider,api_class,min_interval_ms) VALUES ('unknown-cloud','identity',20)",
	} {
		if _, err := db.ExecContext(ctx, query); err == nil {
			t.Fatal("read budget migration accepted an unsupported provider")
		}
	}
}
