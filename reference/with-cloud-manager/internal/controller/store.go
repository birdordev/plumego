package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

const RedfishScheduleMigration = "0117_redfish_schedules"
const ScheduleConfigMigration = "0136_inventory_schedule_config"
const AccountDispatchMigration = "0137_inventory_account_dispatch"
const TenantDispatchMigration = "0138_inventory_tenant_dispatch"
const BucketSettingScheduleMigration = "0145_bucket_setting_schedules"
const DatabaseObservationScheduleMigration = "0170_database_observation_schedules"
const WorkloadWatchDispatchMigration = "0225_workload_watch_account_dispatch"
const WorkloadWatchAccountDueMigration = "0226_workload_watch_account_due"
const ScheduleFailureMigration = "0227_inventory_schedule_failure"
const VerifiedSuccessMigration = "0228_inventory_verified_success"
const VerifiedFailureMigration = "0229_inventory_verified_failure"
const SiteNodesMigration = "0315_kubernetes_site_nodes"
const SiteClaimsMigration = "0342_kubernetes_site_claims"
const SiteServicesMigration = "0343_kubernetes_site_services"
const SiteIngressesMigration = "0344_kubernetes_site_ingresses"
const SiteNamespacePoliciesMigration = "0345_kubernetes_site_namespace_policies"
const SiteWorkloadPoliciesMigration = "0346_kubernetes_site_workload_policies"
const SiteVolumeSnapshotsMigration = "0366_kubernetes_site_volume_snapshots"
const SiteStorageClassesMigration = "0365_kubernetes_site_storage_classes"
const SiteNetworkPoliciesMigration = "0363_kubernetes_site_network_policies"

var ErrStale = errors.New("inventory schedule lease expired or was replaced")

func Migrate(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, "0004_inventory_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0036_network_asset_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0041_snapshot_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0057_load_balancer_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0068_dns_zone_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0077_database_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0079_object_bucket_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0081_cache_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0083_kubernetes_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0085_cluster_node_pool_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0087_cluster_workload_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0089_cluster_workload_watch_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0099_idle_schedules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishScheduleMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ScheduleConfigMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AccountDispatchMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, TenantDispatchMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, BucketSettingScheduleMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DatabaseObservationScheduleMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, dbschema.CloudReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, HybridReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, SiteReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, KubernetesSiteReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, IdleReadCooldownMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, InventoryEventRefreshMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishDeliveryReceiptsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishDeliveryDigestMigration); err != nil {
		return err
	}
	if err := migrateRedfishDeliveryScanProof(ctx, db); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishEventSubscriptionsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadWatchDispatchMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadWatchAccountDueMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ScheduleFailureMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, VerifiedSuccessMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, VerifiedFailureMigration)
}

const (
	NodeScheduleKind                  = "kubernetes-nodes"
	ClaimScheduleKind                 = "kubernetes-claims"
	ServiceScheduleKind               = "kubernetes-services"
	IngressScheduleKind               = "kubernetes-ingresses"
	NamespacePolicyScheduleKind       = "kubernetes-namespace-policies"
	WorkloadPolicyScheduleKind        = "kubernetes-workload-policies"
	VolumeSnapshotScheduleKind        = "kubernetes-volume-snapshots"
	StorageClassScheduleKind          = "kubernetes-storage-classes"
	NetworkPolicyScheduleKind         = "kubernetes-network-policies"
	NodePoolScheduleKind              = "kubernetes-node-pools"
	WorkloadScheduleKind              = "kubernetes-workloads"
	WorkloadWatchScheduleKind         = "kubernetes-workload-watch"
	CacheBackupScheduleKind           = "cache-backups"
	DatabaseBackupScheduleKind        = "database-backups"
	DatabaseRestoreWindowScheduleKind = "database-restore-windows"
)

type Task struct {
	ScheduleKind       string
	Key                inventory.Key
	TargetID           string
	Provider           string
	CredentialRef      string
	CredentialRevision int64
	Lease              inventory.ScheduleLease
}

type job struct {
	task                          Task
	id, fence                     int64
	interval                      time.Duration
	failures                      int
	accountLimited                bool
	dueAt, claimedAt, activatedAt time.Time
}

type Store struct {
	db                *sql.DB
	observeDispatch   func(DispatchObservation)
	observeWatchRound func(WorkloadWatchRoundObservation)
	inventorySlots    *inventoryTenantSlots
}

func NewStore(db *sql.DB) Store { return Store{db: db} }

func (s Store) claim(ctx context.Context, lease time.Duration, pool schedulePool) (job, error) {
	switch pool {
	case inventoryPool:
		return s.claimAccountSchedule(ctx, lease)
	case workloadWatchPool:
		return s.claimWorkloadWatch(ctx, lease)
	}
	return s.claimIdleAnalysis(ctx, lease)
}

// 版本回退期间，旧进程写的新完成时间不能沿用之前的失败凭据代次。
const verifiedFailureRevision = `CASE WHEN last_verified_failure_at=last_finished_at THEN last_verified_failure_revision END`

func scanLeasedSchedule(row *sql.Row, extra ...any) (job, error) {
	var j job
	var period int64
	var failedRevision sql.NullInt64
	destinations := []any{&j.id, &j.fence, &j.task.Key.Tenant, &j.task.Key.Account, &j.task.Key.Region, &j.task.ScheduleKind,
		&j.task.TargetID, &j.task.Provider, &j.task.CredentialRef, &j.task.CredentialRevision, &period, &j.failures, &failedRevision}
	err := row.Scan(append(destinations, extra...)...)
	if err != nil {
		return job{}, err
	}
	if !failedRevision.Valid || failedRevision.Int64 != j.task.CredentialRevision {
		j.failures = 0
	}
	j.task.Key.Kind = provider.Kind(j.task.ScheduleKind)
	if isClusterObservationSchedule(j.task.Key.Kind) {
		j.task.Key.Kind = provider.KubernetesCluster
	}
	switch j.task.ScheduleKind {
	case IdleScheduleKind:
		j.task.Key.Kind = provider.Instance
	case BucketEncryptionScheduleKind, BucketVersioningScheduleKind, BucketACLScheduleKind, BucketPublicAccessBlockScheduleKind, BucketReplicationScheduleKind, BucketLifecycleScheduleKind, BucketRetentionScheduleKind:
		j.task.Key.Kind = provider.ObjectBucket
	case CacheBackupScheduleKind:
		j.task.Key.Kind = provider.CacheInstance
	case DatabaseBackupScheduleKind, DatabaseRestoreWindowScheduleKind:
		j.task.Key.Kind = provider.DatabaseInstance
	}
	j.interval = time.Duration(period) * time.Second
	j.task.Lease = inventory.ScheduleLease{ID: j.id, Fence: j.fence}
	return j, nil
}

func (s Store) finish(ctx context.Context, j job, result attemptResult, publish Publish) error {
	observeWatch := j.task.ScheduleKind == WorkloadWatchScheduleKind && s.observeWatchRound != nil
	reportFailure := observeWatch && (result.outcome == "failure" || result.outcome == "throttled")
	cooldown := accountCooldown(result.outcome, result.delay)
	idleThrottle := j.task.ScheduleKind == IdleScheduleKind && cooldown > 0
	if publish == nil && !j.accountLimited && !reportFailure && !idleThrottle {
		_, err := finishSchedule(ctx, s.db, j, result, false)
		return err
	}
	var finished scheduleFinish
	var snapshot *inventory.WorkloadWatchSnapshotEvidence
	var preparedToCommit bool
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if idleThrottle {
			if err := recordIdleReadCooldown(ctx, tx, j, cooldown); err != nil {
				return err
			}
		}
		var err error
		finished, err = finishSchedule(ctx, tx, j, result, publish != nil)
		if err != nil {
			return err
		}
		if publish != nil {
			if err := publish(ctx, tx); err != nil {
				return err
			}
			if observeWatch && result.outcome == "success" {
				published, err := inventory.ReadPublishedWorkloadWatch(ctx, tx, j.task.Key, j.task.TargetID, j.task.CredentialRevision)
				if err != nil {
					return err
				}
				snapshot = &published
			}
		}
		if j.accountLimited {
			if err := releaseAccountDispatch(ctx, tx, j, cooldown); err != nil {
				return err
			}
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp() < $1`, finished.expiry).Scan(&active); err != nil {
			return err
		}
		if !active {
			return ErrStale
		}
		preparedToCommit = true
		return nil
	})
	if snapshot == nil && !reportFailure {
		return err
	}
	if err != nil {
		if !preparedToCommit || !pgretry.Retryable(err) {
			return err
		}
		committed, verifyErr := s.workloadWatchRoundCommitted(ctx, j, finished.at, result.outcome)
		if !committed || verifyErr != nil {
			return errors.Join(err, verifyErr)
		}
	}
	s.reportWorkloadWatchRound(ctx, j, finished.at, result.outcome, snapshot)
	return nil
}

type scheduleQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type scheduleFinish struct {
	expiry, at time.Time
}

func finishSchedule(ctx context.Context, db scheduleQuerier, j job, result attemptResult, publishing bool) (scheduleFinish, error) {
	var finished scheduleFinish
	verifySuccess := result.outcome == "success" && j.task.TargetID != "" && (j.task.ScheduleKind != IdleScheduleKind || publishing)
	err := db.QueryRowContext(ctx, `WITH locked AS MATERIALIZED (
		SELECT schedule_id,lease_until FROM cmp_inventory_schedules
		WHERE schedule_id=$1 AND fence=$2 AND enabled AND lease_until>clock_timestamp()
		  AND (tenant_id,account_id,region,kind,target_id)=($6,$7,$8,$9,$10)
		  AND EXISTS (SELECT 1 FROM cmp_cloud_accounts WHERE (tenant_id,account_id,credential_revision)=($6,$7,$13)
		      AND mode IN ('read_only','write_enabled') FOR SHARE)
		FOR UPDATE
	), stamp AS MATERIALIZED (
		SELECT schedule_id,lease_until,clock_timestamp() AS at_time FROM locked
	)
		UPDATE cmp_inventory_schedules AS s
		SET last_outcome=$3,last_finished_at=stamp.at_time,
		    last_failure_reason=NULLIF($12,''),
		    last_failure_at=CASE WHEN $12<>'' THEN stamp.at_time END,
		    last_verified_failure_at=CASE WHEN $5>0 THEN stamp.at_time END,
		    last_verified_failure_revision=CASE WHEN $5>0 THEN $13 END,
		    next_at=CASE WHEN $3='success' AND event_refresh_pending THEN stamp.at_time
		                 ELSE stamp.at_time+$4*interval '1 millisecond' END,
		    event_refresh_pending=event_refresh_pending AND $3<>'success',
		    lease_until=NULL,failures=$5,
		    last_success_at=CASE WHEN $11 THEN stamp.at_time ELSE last_success_at END,
		    last_verified_success_at=CASE WHEN $11 THEN stamp.at_time ELSE last_verified_success_at END,
		    last_verified_success_revision=CASE WHEN $11 THEN $13 ELSE last_verified_success_revision END
		FROM stamp
		WHERE s.schedule_id=stamp.schedule_id AND stamp.lease_until>stamp.at_time
		RETURNING stamp.lease_until,stamp.at_time`,
		j.id, j.fence, result.outcome, result.delay.Milliseconds(), result.failures, j.task.Key.Tenant, j.task.Key.Account, j.task.Key.Region,
		j.task.ScheduleKind, j.task.TargetID, verifySuccess, result.reason, j.task.CredentialRevision).
		Scan(&finished.expiry, &finished.at)
	if errors.Is(err, sql.ErrNoRows) {
		return scheduleFinish{}, ErrStale
	}
	return finished, err
}

func (s Store) release(ctx context.Context, j job, cooldown time.Duration) error {
	if j.task.ScheduleKind == IdleScheduleKind && cooldown > 0 {
		return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
			if err := recordIdleReadCooldown(ctx, tx, j, cooldown); err != nil {
				return err
			}
			return releaseSchedule(ctx, tx, j)
		})
	}
	if !j.accountLimited {
		return releaseSchedule(ctx, s.db, j)
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if cooldown > 0 {
			// 先锁定账号。旧凭据的反馈可以释放原租约，但不能延迟新凭据。
			var current bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_cloud_accounts
				WHERE (tenant_id,account_id,credential_revision)=($1,$2,$3)
				  AND mode IN ('read_only','write_enabled') FOR SHARE)`, j.task.Key.Tenant, j.task.Key.Account, j.task.CredentialRevision).Scan(&current)
			if err != nil {
				return err
			}
			if !current {
				cooldown = 0
			}
		}
		if err := releaseSchedule(ctx, tx, j); err != nil {
			return err
		}
		return releaseAccountDispatch(ctx, tx, j, cooldown)
	})
}

type scheduleExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func releaseSchedule(ctx context.Context, db scheduleExecutor, j job) error {
	_, err := db.ExecContext(ctx,
		"UPDATE cmp_inventory_schedules SET lease_until=NULL WHERE schedule_id=$1 AND fence=$2", j.id, j.fence)
	return err
}
