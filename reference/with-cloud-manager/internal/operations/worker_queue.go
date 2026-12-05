package operations

import (
	"errors"

	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"
)

const ObservationWorkerMigration = "0139_operation_observation_worker"
const WorkerRotationMigration = "0175_operation_worker_rotation"
const WorkerPoolsMigration = "0176_operation_worker_pools"
const WorkerPoolRotationMigration = "0354_operation_worker_pool_rotation"

// WithObservationOnly restricts reservation to operations that already have a dispatch
// record, forbidding first dispatch and automatic retries.
func (s Store) WithObservationOnly() Store {
	s.observationOnly = true
	return s.withWorkerQueue()
}

// WithWorkerTenant limits the operation Worker's reservation to the given tenant.
func (s Store) WithWorkerTenant(tenant string) Store {
	s.workerTenant = tenant
	return s
}

// WithTenantRotation makes the shared Worker rotate across tenants by last claim turn.
func (s Store) WithTenantRotation() Store {
	s.rotateTenants = true
	return s.withWorkerQueue()
}

// WithWorkerPool limits the Worker's reservation and expiration cleanup to an operation pool.
func (s Store) WithWorkerPool(pool string) (Store, error) {
	switch pool {
	case "", "all", "short", "long":
		s.workerPool = pool
	default:
		return Store{}, errors.New("operation worker pool must be all, short or long")
	}
	return s.withWorkerQueue(), nil
}

func (s Store) withWorkerQueue() Store {
	cfg := mqstore.DefaultSQLConfig()
	cfg.Table = "cmp_operation_tasks"
	cfg.DLQTable = "cmp_operation_dlq"
	cfg.AttemptsTable = "cmp_operation_attempts"
	cfg.BlockedClaimsTable = "cmp_operation_cooldown_blocked_claims"
	rotationTable := "cmp_operation_tenant_dispatch"
	switch s.workerPool {
	case "short":
		cfg.ReservationScopeTable = "cmp_operation_short_tasks"
		rotationTable = "cmp_operation_short_tenant_dispatch"
	case "long":
		cfg.ReservationScopeTable = "cmp_operation_long_tasks"
		rotationTable = "cmp_operation_long_tenant_dispatch"
	}
	if s.rotateTenants {
		cfg.TenantRotationTable = rotationTable
	}
	if s.observationOnly {
		cfg.BlockedClaimsTable = "cmp_operation_observation_blocked_claims"
		cfg.DeferredExpiration = true
	}
	s.queue = mqstore.NewSQL(s.db, cfg)
	return s
}
