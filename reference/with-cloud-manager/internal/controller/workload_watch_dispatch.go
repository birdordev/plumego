package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/migrations"
)

const workloadWatchAccountLimit = 2

const (
	WorkloadWatchRoundEvent            = "workload_watch_round_committed"
	WorkloadWatchRoundFailedEvent      = "workload_watch_round_failed"
	WorkloadWatchRoundUnconfirmedEvent = "workload_watch_round_confirmation_unavailable"
)

type WorkloadWatchRoundObservation struct {
	Tenant, Account, Provider string
	ScheduleID, Fence         int64
	FinishedAt, CommittedBy   time.Time
	Outcome                   string
	Snapshot                  *inventory.WorkloadWatchSnapshotEvidence
}

func (s Store) workloadWatchRoundCommitted(ctx context.Context, j job, finishedAt time.Time, outcome string) (bool, error) {
	var committed bool
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		return s.db.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery() AND EXISTS (
			SELECT 1 FROM cmp_inventory_schedules
			WHERE schedule_id=$1 AND fence=$2 AND lease_until IS NULL
			  AND last_finished_at=$3 AND last_outcome=$4
		)`, j.id, j.fence, finishedAt, outcome).Scan(&committed)
	})
	return committed, err
}

func (s Store) reportWorkloadWatchRound(ctx context.Context, j job, finishedAt time.Time, outcome string, snapshot *inventory.WorkloadWatchSnapshotEvidence) {
	if j.task.ScheduleKind != WorkloadWatchScheduleKind || s.observeWatchRound == nil {
		return
	}
	event := WorkloadWatchRoundObservation{
		Tenant: j.task.Key.Tenant, Account: j.task.Key.Account, Provider: j.task.Provider,
		ScheduleID: j.id, Fence: j.fence, FinishedAt: finishedAt.UTC(), Outcome: outcome, Snapshot: snapshot,
	}
	// The clock read bounds the completed commit even if publication or commit waited on storage.
	if err := s.db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&event.CommittedBy); err != nil ||
		event.CommittedBy.Before(finishedAt) {
		event.CommittedBy = time.Time{}
	}
	event.CommittedBy = event.CommittedBy.UTC()
	s.observeWatchRound(event)
}

// WithWorkloadWatchRoundObserver sets an observer invoked after a watch publication commits.
func (s Store) WithWorkloadWatchRoundObserver(observe func(WorkloadWatchRoundObservation)) Store {
	s.observeWatchRound = observe
	return s
}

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
	var claim scheduleClaim
	var dueAt, claimedAt time.Time
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, migrations.WorkloadWatchClaim(), workloadWatchAccountLimit-1).Scan(&id)
		if err != nil {
			return err
		}

		// The account locks may be older than the claim query's snapshot, so the next
		// statement re-checks active leases while the account rows are held.
		var leased scheduleClaim
		j, err = scanLeasedSchedule(tx.QueryRowContext(ctx, `
			WITH stamp AS MATERIALIZED (SELECT clock_timestamp() AS claimed_at)
			UPDATE cmp_inventory_schedules AS s
			SET fence=s.fence+1,lease_until=stamp.claimed_at+$3*interval '1 millisecond'
			FROM cmp_cloud_accounts AS a CROSS JOIN stamp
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
				a.provider,a.credential_ref,a.credential_revision,s.interval_seconds,s.failures,`+verifiedFailureRevision+`,s.next_at,stamp.claimed_at,s.xmin::text,s.lease_until`,
			workloadWatchAccountLimit-1, id, lease.Milliseconds()), &dueAt, &claimedAt, &leased.version, &leased.expiry)
		if errors.Is(err, sql.ErrNoRows) {
			return errDispatchContended
		}
		if err != nil {
			return err
		}
		claim = leased
		return nil
	})
	if err := s.confirmScheduleClaim(ctx, j, claim, err); err != nil {
		return job{}, err
	}
	s.reportDispatch(j, dueAt, claimedAt)
	return j, nil
}
