package inventory

import (
	"crypto/sha256"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInstanceSearchIndex(t *testing.T) {
	ctx := t.Context()
	db := dbtest.Open(t)
	for _, migrate := range []func() error{
		func() error { return identity.Migrate(ctx, db) },
		func() error { return identity.MigrateServiceTokens(ctx, db) },
		func() error { return Migrate(ctx, db) },
	} {
		if err := migrate(); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project'),('tenant','hidden');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			VALUES ('tenant','agent','service','local','agent');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			VALUES ('tenant','project','agent','viewer');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
			VALUES ('tenant','visible','project','aws-ec2','aws:1','profile/1','read_only'),
			       ('tenant','private','hidden','aws-ec2','aws:2','profile/2','read_only');
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
			SELECT tenant_id,account_id,region,'instance',credential_revision,now() FROM cmp_cloud_accounts
			CROSS JOIN (VALUES ('region-1'),('region-2')) AS regions(region);
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation,public_addresses,instance_type,removed_at)
			SELECT scope_id,asset.id,asset.name,'running',1,asset.addresses::jsonb,asset.instance_type,
			       CASE WHEN asset.id='gone' THEN now() END
			FROM cmp_inventory_scopes AS scope JOIN (VALUES
				('visible','region-1','instance-1','Shanghai Node East','["192.0.2.17"]','Compute.S6'),
				('visible','region-2','instance-2','Shanghai Node West','[]',''),
				('visible','region-2','bcd-gap','ABC candidate','[]',''),
				('visible','region-2','gone','Shanghai Node Removed','[]',''),
				('private','region-1','hidden','Shanghai Node Private','[]','')
			) AS asset(account,region,id,name,addresses,instance_type)
			ON asset.account=scope.account_id AND asset.region=scope.region;`)
	token := strings.Repeat("test-inventory-search-", 3)
	digest := sha256.Sum256([]byte(token))
	exec(`INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','agent',now()+interval '10 minutes')`, digest[:])
	if err := MigrateInstanceSearchIndex(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec("REINDEX INDEX CONCURRENTLY cmp_inventory_live_instance_search")
	store := NewStore(db)
	for _, tc := range []struct {
		term string
		want []string
	}{
		{"Sha", []string{"instance-1", "instance-2"}},
		{"Sh", []string{"instance-1", "instance-2"}},
		{"0.2.17", []string{"instance-1"}},
		{"COMPUTE.s6", []string{"instance-1"}},
		{"aBcD", nil}, // Each trigram may hit a separate field; the full keyword must still be contiguous in one field.
	} {
		q := Query{Tenant: "tenant", Project: "project", Kind: provider.Instance, Search: tc.term, Limit: 1}
		var ids []string
		for range len(tc.want) + 1 {
			page, err := store.List(ctx, token, q)
			if err != nil {
				t.Fatalf("search %q: %v", tc.term, err)
			}
			for _, item := range page.Items {
				ids = append(ids, item.ID)
			}
			q.Cursor = page.Next
			if q.Cursor == "" {
				break
			}
		}
		if !slices.Equal(ids, tc.want) || q.Cursor != "" {
			t.Errorf("search %q = %v, want %v, remaining page %v", tc.term, ids, tc.want, q.Cursor != "")
		}
	}
}
