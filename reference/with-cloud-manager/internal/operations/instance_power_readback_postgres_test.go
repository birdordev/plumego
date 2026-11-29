package operations

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInstancePowerReadback(t *testing.T) {
	for _, tc := range []struct{ provider, action, initial, observed string }{
		{"aws-ec2", "start", "stopped", "running"},
		{"openstack", "stop", "ACTIVE", "SHUTOFF"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			db, ctx := dbtest.Open(t), t.Context()
			if err := errors.Join(identity.Migrate(ctx, db), identity.MigrateServiceTokens(ctx, db), identity.MigrateAccounts(ctx, db),
				identity.MigrateAccountWriteMode(ctx, db), inventory.Migrate(ctx, db), Migrate(ctx, db)); err != nil {
				t.Fatal(err)
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO cmp_tenants VALUES ('tenant');
				INSERT INTO cmp_projects VALUES ('tenant','project');
				INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
					('tenant','operator','service','fixture','operator');
				INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
					('tenant','project','operator','operator');
				INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash)
					VALUES ('readback','tenant','project',decode(repeat('00',32),'hex'));`)
			exec(`INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
				VALUES ('tenant','account','project',$1,'fixture/ref','fixture:remote','write_enabled')`, tc.provider)
			const token = "fixture-power-readback-operator-token"
			hash := sha256.Sum256([]byte(token))
			exec(`INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
				VALUES ($1,'tenant','operator',now()+interval '5 minutes')`, hash[:])
			assets := inventory.NewStore(db)
			key := inventory.Key{Tenant: "tenant", Account: "account", Region: "region", Kind: provider.Instance}
			scan, err := assets.Claim(ctx, key, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,'vm','vm',$1,generation FROM cmp_inventory_scopes`, tc.initial)
			store := NewStore(db)
			scope := identity.Scope{Tenant: key.Tenant, Project: "project"}
			op, err := store.Submit(ctx, token, scope, "power", 1,
				Input{Account: key.Account, Region: key.Region, AssetID: "vm", Action: tc.action})
			if err != nil {
				t.Fatal(err)
			}
			client := &fixtureOperator{state: tc.observed, fail: context.DeadlineExceeded}
			step := func(wantFailure bool) {
				t.Helper()
				done, err := store.step(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
					return client, nil
				})
				if !done || (err != nil) != wantFailure {
					t.Fatalf("worker processed=%v err=%v", done, err)
				}
			}
			step(false)
			exec("UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1", op.ID)
			exec(`ALTER TABLE cmp_instance_operation_events ADD CONSTRAINT fail_power_confirmation
				CHECK (status<>'succeeded') NOT VALID`)
			step(true)
			assertReadback := func(operationStatus, assetStatus, source string, scanActive, published bool) {
				t.Helper()
				var actualOperation, actualAsset, actualSource string
				var actualScan, actualPublished bool
				err := db.QueryRowContext(ctx, `SELECT p.status,o.status,o.power_observation_source,s.running,
					EXISTS (SELECT 1 FROM cmp_operation_event_outbox WHERE event_type='instance.operation.succeeded')
					FROM cmp_instance_operations p JOIN cmp_inventory_scopes s USING (scope_id)
					JOIN cmp_inventory_objects o ON (o.scope_id,o.external_id)=(p.scope_id,p.external_id)
					WHERE p.operation_id=$1`, op.ID).
					Scan(&actualOperation, &actualAsset, &actualSource, &actualScan, &actualPublished)
				if err != nil || actualOperation != operationStatus || actualAsset != assetStatus || actualSource != source ||
					actualScan != scanActive || actualPublished != published {
					t.Fatalf("readback operation=%q asset=%q source=%q scan=%v published=%v err=%v",
						actualOperation, actualAsset, actualSource, actualScan, actualPublished, err)
				}
			}
			assertReadback("observing", tc.initial, "inventory_snapshot", true, false)
			exec("ALTER TABLE cmp_instance_operation_events DROP CONSTRAINT fail_power_confirmation")
			exec("UPDATE cmp_operation_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1", op.ID)
			step(false)
			assertReadback("succeeded", tc.observed, "operation_readback", false, true)
			if _, _, err := assets.ScanPage(ctx, scan, lateInventoryPage{}); !errors.Is(err, inventory.ErrStale) {
				t.Fatalf("superseded inventory lease can still publish: %v", err)
			}
			if client.sends != 1 || client.observations != 2 {
				t.Fatalf("got %d writes and %d readbacks", client.sends, client.observations)
			}
		})
	}
}
