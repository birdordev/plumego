package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type correctionFixtureOperator struct {
	fixtureOperator
	onObserve func()
}

func (f *correctionFixtureOperator) PrepareObservedInstancePower(ctx context.Context, scope provider.Scope, id, action string) (provider.Object, func(context.Context) (string, error), error) {
	if f.onObserve != nil {
		f.onObserve()
	}
	object, err := f.Observe(ctx, scope, id)
	return object, func(ctx context.Context) (string, error) { return f.ApplyInstance(ctx, scope, id, action) }, err
}

func TestAcceptancePowerCorrectionFences(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, identity.MigrateServiceTokens, identity.MigrateAccounts, identity.MigrateAccountWriteMode, inventory.Migrate, Migrate,
	} {
		if err := migrate(ctx, db); err != nil {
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
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
		('tenant','operator','service','fixture','operator'),('tenant','reviewer','service','fixture','reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
		('tenant','project','operator','operator'),('tenant','project','reviewer','approver');
		INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('tenant','account','project','tencent-cvm','fixture/ref','fixture-owner','write_enabled');
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant','account','ap-test','instance',1,now());
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,id,id,'STOPPED',generation FROM cmp_inventory_scopes
		 CROSS JOIN (VALUES ('before-approval'),('before-dispatch'),('already-running')) AS ids(id);
		INSERT INTO cmp_instance_desired_power
			(tenant_id,project_id,scope_id,external_id,state,max_age_seconds,ownership_revision,ownership_source,modified_at)
		SELECT 'tenant','project',scope_id,external_id,'running',900,1,'account',observed_at FROM cmp_inventory_objects`)
	const requester, reviewer = "fixture-correction-operator-token", "fixture-correction-approver-token"
	for id, token := range map[string]string{"operator": requester, "reviewer": reviewer} {
		hash := sha256.Sum256([]byte(token))
		exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'tenant',$2,now()+interval '5 minutes')`, hash[:], id)
	}
	store := NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	submit := func(id string) Operation {
		t.Helper()
		input := PowerCorrectionInput{Account: "account", Region: "ap-test", AssetID: id, DesiredRevision: 1, DesiredState: "running"}
		if err := db.QueryRowContext(ctx, "SELECT observed_at FROM cmp_inventory_objects WHERE external_id=$1", id).Scan(&input.ObservedAt); err != nil {
			t.Fatal(err)
		}
		op, err := store.SubmitPowerCorrection(ctx, requester, scope, id, 1, input)
		if err != nil || op.Status != "awaiting_approval" {
			t.Fatalf("power correction submission: %+v %v", op, err)
		}
		return op
	}
	approve := func(op Operation, want error) {
		t.Helper()
		result, err := store.Approve(ctx, reviewer, scope, op.ID, Approval{Decision: "approve"})
		if !errors.Is(err, want) || (want == nil && result.Status != "queued") {
			t.Fatalf("power correction approval: %+v %v expected %v", result, err, want)
		}
	}
	beforeApproval := submit("before-approval")
	exec("UPDATE cmp_instance_desired_power SET revision=2 WHERE external_id='before-approval'")
	approve(beforeApproval, identity.ErrAccountStale)

	beforeDispatch := submit("before-dispatch")
	approve(beforeDispatch, nil)
	now, err := store.dbTime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := store.queue.Reserve(ctx, mq.ReserveOptions{Topics: []string{topic}, Limit: 1,
		ConsumerID: "legacy-worker", Lease: time.Minute, Now: now})
	if err != nil || len(legacy) != 0 {
		t.Fatalf("unfinished legacy Worker claimed a correction: %v %v", legacy, err)
	}
	client := &correctionFixtureOperator{fixtureOperator: fixtureOperator{state: "STOPPED"}}
	client.onObserve = func() {
		exec("UPDATE cmp_instance_desired_power SET revision=2,state='unset' WHERE external_id='before-dispatch'")
	}
	step := func() {
		t.Helper()
		did, err := store.step(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return client, nil
		})
		if !did || err != nil {
			t.Fatalf("power correction Worker: did=%t error=%v", did, err)
		}
	}
	step()
	result, err := store.Get(ctx, requester, scope, beforeDispatch.ID)
	if err != nil || result.OutcomeReason != "dispatch_unavailable" || result.Status != "failed" || client.sends != 0 {
		t.Fatalf("changed expectation still allowed dispatch: %+v %v sends=%d", result, err, client.sends)
	}

	aligned := submit("already-running")
	approve(aligned, nil)
	client.onObserve, client.state = nil, "RUNNING"
	step()
	result, err = store.Get(ctx, requester, scope, aligned.ID)
	if err != nil || result.Status != "succeeded" || result.OutcomeReason != "already_at_expected_power" || client.sends != 0 ||
		result.PowerCorrectionIntent == nil || result.PowerCorrectionIntent.ObservedState != "stopped" {
		t.Fatalf("already corrected asset: %+v %v sends=%d", result, err, client.sends)
	}
	report, err := inventory.NewStore(db).DesiredInstancePower(ctx, requester, scope, inventory.InstancePowerTarget{
		Account: "account", Region: "ap-test", ID: aligned.AssetID,
	})
	if err != nil || report.Assessment != "aligned" || report.Observation.Source != "operation_readback" {
		t.Fatalf("pre-dispatch readback was not projected: %+v %v", report, err)
	}
}
