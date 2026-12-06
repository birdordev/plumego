package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceDatabaseRecoveryRejectsPlacementDrift(t *testing.T) {
	t.Run("tencent-point-in-time", func(t *testing.T) {
		checkTencentDatabaseRecovery(t, false, recoverySettlementGuard)
	})
	t.Run("alibaba-backup", func(t *testing.T) {
		checkAlibabaDatabaseRecovery(t, "MySQL", "Basic", true, recoverySettlementGuard)
	})
	t.Run("alibaba-postgresql", func(t *testing.T) {
		checkAlibabaDatabaseRecovery(t, "PostgreSQL", "HighAvailability", false, recoverySettlementGuard)
	})
	t.Run("alibaba-sqlserver", func(t *testing.T) {
		checkAlibabaDatabaseRecovery(t, "SQLServer", "Basic", true, recoverySettlementGuard)
	})
	t.Run("huawei-backup", func(t *testing.T) {
		checkHuaweiDatabaseRecovery(t, "mysql", true, recoverySettlementGuard)
	})
	t.Run("huawei-postgresql", func(t *testing.T) {
		checkHuaweiDatabaseRecovery(t, "postgresql", false, recoverySettlementGuard)
	})
	t.Run("huawei-sqlserver", func(t *testing.T) {
		checkHuaweiDatabaseRecovery(t, "sqlserver", true, recoverySettlementGuard)
	})
}

type guardedRecoveryFixtureOperator struct {
	provider.InstanceOperator
	provider.OperationWriteGuard
	provider.DatabaseRecoverer
	afterObservation func(context.Context) error
}

func (client guardedRecoveryFixtureOperator) ObserveDatabaseRecovery(ctx context.Context, scope provider.Scope, spec provider.DatabaseRecovery, operationID string, receipt provider.LaunchReceipt) (provider.Object, error) {
	object, err := client.DatabaseRecoverer.ObserveDatabaseRecovery(ctx, scope, spec, operationID, receipt)
	if err != nil || object.ID == "" {
		return object, err
	}
	return object, client.afterObservation(ctx)
}

func verifyDatabaseRecoverySettlementGuard(t *testing.T, db *sql.DB, input operations.DatabaseRecoveryInput, config publiccloud.Config,
	transport http.RoundTripper, writes func() int32, bindFixture func(string), target string,
) {
	t.Helper()
	const subnet = `FROM cmp_inventory_scopes AS s WHERE o.scope_id=s.scope_id
		AND (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=('tenant',$1,$2,'subnet',$3)`
	var links []byte
	err := db.QueryRowContext(t.Context(), `SELECT o.links FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING(scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=('tenant',$1,$2,'subnet',$3)`,
		input.Account, input.Region, input.Subnet).Scan(&links)
	if err != nil {
		t.Fatal(err)
	}
	var observations atomic.Int32
	connect := cloudDispatchFixtureConnector(config, transport)
	store := operations.NewStore(db)
	worker, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.WithDispatchRevision(managedBackupEvidenceRevision).RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := connect(ctx, binding, nil)
			if err != nil {
				return nil, err
			}
			return guardedRecoveryFixtureOperator{
				InstanceOperator: client, OperationWriteGuard: client.(provider.OperationWriteGuard), DatabaseRecoverer: client.(provider.DatabaseRecoverer),
				afterObservation: func(ctx context.Context) error {
					if observations.Add(1) != 1 {
						return nil
					}
					_, err := db.ExecContext(ctx, `UPDATE cmp_inventory_objects AS o SET links='[]' `+subnet, input.Account, input.Region, input.Subnet)
					return err
				},
			}, nil
		})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("database recovery worker did not stop")
		}
	})
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := store.SubmitDatabaseRecovery(t.Context(), recoveryActor, scope, "recovery-settlement-guard", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if bindFixture != nil {
		bindFixture(op.ID)
	}
	if _, err := store.Approve(t.Context(), recoveryReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	wait := func(state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, recoveryActor, op.ID, state, true)
	}
	held := wait("needs_review")
	if held.OutcomeReason != "database_recovery_requires_evidence" || held.ProviderRequestID == "" || writes() != 1 || observations.Load() != 1 {
		t.Fatalf("settlement did not stop after a valid readback: %+v, writes=%d observations=%d", held, writes(), observations.Load())
	}
	assertDatabaseRecoverySettlement(t, db, op.ID, target, false)

	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "fixture/placement-drift")
	if op := wait("needs_review"); op.OutcomeReason != "observation_unavailable" || observations.Load() != 1 || writes() != 1 {
		t.Fatalf("retry bypassed placement validation: %+v, writes=%d observations=%d", op, writes(), observations.Load())
	}

	pitrExec(t, db, `UPDATE cmp_inventory_objects AS o SET links=$4::jsonb `+subnet, input.Account, input.Region, input.Subnet, links)
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "fixture/placement-restored")
	settled := wait("succeeded")
	if settled.ProviderRequestID != held.ProviderRequestID || writes() != 1 || observations.Load() != 2 {
		t.Fatalf("retry failed to settle the original dispatch: %+v, writes=%d observations=%d", settled, writes(), observations.Load())
	}
	assertDatabaseRecoverySettlement(t, db, op.ID, target, true)
	checkDatabaseRecoveryEvidence(t, db, config, transport, settled, writes)
}

func assertDatabaseRecoverySettlement(t *testing.T, db *sql.DB, operationID, target string, settled bool) {
	t.Helper()
	wantEvents := 0
	if settled {
		wantEvents = 1
	}
	var registered, inventoried, owned, reserved bool
	var events int
	err := db.QueryRowContext(t.Context(), `SELECT i.registered_scope_id IS NOT NULL AND i.provider_resource_id=$2,
		EXISTS (SELECT FROM cmp_inventory_objects WHERE (scope_id,external_id)=(o.scope_id,$2)),
		EXISTS (SELECT FROM cmp_asset_ownership WHERE (scope_id,external_id,project_id)=(o.scope_id,$2,'project')),
		EXISTS (SELECT FROM cmp_database_rename_reservations WHERE operation_id=$1),
		(SELECT count(*) FROM cmp_operation_event_outbox AS box JOIN cmp_instance_operation_events AS e ON e.event_id=box.sequence
		 WHERE e.operation_id=$1 AND box.event_type='database-instance.operation.succeeded')
		FROM cmp_database_recovery_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE operation_id=$1`,
		operationID, target).Scan(&registered, &inventoried, &owned, &reserved, &events)
	if err != nil || registered != settled || inventoried != settled || owned != settled || reserved == settled || events != wantEvents {
		t.Fatalf("settlement=%t registry=%t inventory=%t ownership=%t reservation=%t success events=%d err=%v", settled, registered, inventoried, owned, reserved, events, err)
	}
}
