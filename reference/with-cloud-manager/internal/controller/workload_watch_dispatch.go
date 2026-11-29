package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/migrations"
)

const workloadWatchAccountLimit = 2

func (s Store) claimWorkloadWatch(ctx context.Context, lease time.Duration) (job, error) {
	for range 2 {
		j, err := s.tryWorkloadWatch(ctx, lease)
		if !errors.Is(err, errDispatchContended) {
			return j, err
		}
	}
	return job{}, sql.ErrNoRows
}

func (s Store) tryWorkloadWatch(ctx context.Context, lease time.Duration) (job, error) {
	var j job
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, migrations.WorkloadWatchClaim(), workloadWatchAccountLimit-1).Scan(&id)
		if err != nil {
			return err
		}

		// The account locks may be older than the claim query's snapshot, so the next
		// statement re-checks active leases while the account rows are held.
		j, err = scanLeasedSchedule(tx.QueryRowContext(ctx, `
			UPDATE cmp_inventory_schedules AS s
			SET fence=s.fence+1,lease_until=clock_timestamp()+$3*interval '1 millisecond'
			FROM cmp_cloud_accounts AS a
			WHERE s.schedule_id=$2 AND (s.tenant_id,s.account_id)=(a.tenant_id,a.account_id)
			  AND s.kind='kubernetes-workload-watch' AND s.enabled
			  AND s.next_at<=statement_timestamp() AND (s.lease_until IS NULL OR s.lease_until<=statement_timestamp())
			  AND a.mode IN ('read_only','write_enabled')
			  AND NOT EXISTS (
				SELECT 1 FROM cmp_inventory_schedules AS active
				WHERE (active.tenant_id,active.account_id)=(s.tenant_id,s.account_id)
				  AND active.kind='kubernetes-workload-watch' AND active.lease_until>statement_timestamp()
				OFFSET $1
			  )
			RETURNING s.schedule_id,s.fence,s.tenant_id,s.account_id,s.region,s.kind,s.target_id,
				a.provider,a.credential_ref,a.credential_revision,s.interval_seconds,s.failures`,
			workloadWatchAccountLimit-1, id, lease.Milliseconds()))
		if errors.Is(err, sql.ErrNoRows) {
			return errDispatchContended
		}
		return err
	})
	if err != nil {
		return job{}, err
	}
	return j, nil
}
