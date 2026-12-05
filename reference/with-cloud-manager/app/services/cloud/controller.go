package cloud

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"time"

	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
	"with-cloud-manager/internal/provider/publiccloud"
)

const ControllerProfilesEnv = "CLOUD_MANAGER_CONTROLLER_PROFILES"

func RunController(ctx context.Context, db *sql.DB, path string, watchOnly bool, dispatchLog io.Writer) error {
	var profiles map[string]string
	if err := LoadPrivateProfile(path, &profiles); err != nil {
		return err
	}
	if len(profiles) == 0 {
		return errors.New("controller needs a credential reference map")
	}
	required := []string{controller.KubernetesSiteReadBudgetMigration, inventory.KubernetesJobFailureObservationsMigration}
	if !watchOnly {
		required = append(required,
			controller.ReadBudgetMigration, dbschema.CloudReadBudgetMigration, controller.HybridReadBudgetMigration, controller.SiteReadBudgetMigration,
			controller.RedfishDeliveryScanProofMigration, controller.RedfishPendingDeliveryIndexMigration,
			inventory.InventoryPageWriteIDMigration, controller.IdleReadCooldownMigration,
			inventory.BucketReplicationMigration, inventory.BucketLifecycleMigration, inventory.BucketRetentionMigration, inventory.BucketACLMigration, inventory.BucketPublicAccessBlockMigration, inventory.CacheBackupsMigration, inventory.CacheProtectionMigration,
			controller.SiteNodesMigration, controller.SiteClaimsMigration, controller.SiteServicesMigration, controller.SiteIngressesMigration, controller.SiteNamespacePoliciesMigration, controller.SiteWorkloadPoliciesMigration, controller.SiteNetworkPoliciesMigration, controller.SiteStorageClassesMigration, controller.SiteVolumeSnapshotsMigration)
	}
	check, cancelCheck := context.WithTimeout(ctx, time.Second)
	var ready bool
	err := db.QueryRowContext(check, `SELECT count(*)=cardinality($1::text[]) FROM cmp_migrations WHERE version=ANY($1::text[])`, required).Scan(&ready)
	cancelCheck()
	if err != nil || !ready {
		return errors.New("inventory controller schema is unavailable; run cloud-manager migrate")
	}
	store := controller.NewStore(db)
	var scanObserver func(inventory.ScanObservation)
	if dispatchLog != nil {
		logger := newControllerLogger(dispatchLog, models.CurrentBuildRevision())
		if watchOnly {
			store = store.WithWorkloadWatchRoundObserver(workloadWatchRoundLogger(logger))
		} else {
			scanObserver = inventoryScanLogger(logger)
		}
		store = store.WithDispatchObserver(inventoryDispatchLogger(logger))
	}
	execute := InventoryScheduleExecutorWithScanObserver(db, profiles, nil, scanObserver)
	if watchOnly {
		if err := store.RunWorkloadWatch(ctx, execute); err != nil {
			return errors.New("inventory controller storage unavailable")
		}
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, 2)
	go func() { results <- store.RunInventory(ctx, execute) }()
	go func() {
		results <- inventory.NewStore(db).RunInstanceResizeOptions(ctx, instanceResizeOptionsReader(profiles, nil))
	}()
	first := <-results
	cancel()
	if err := errors.Join(first, <-results); err != nil {
		return errors.New("inventory controller storage unavailable")
	}
	return nil
}

func InventoryDispatchLogger(output io.Writer) func(controller.DispatchObservation) {
	return inventoryDispatchLogger(newControllerLogger(output, models.CurrentBuildRevision()))
}

func newControllerLogger(output io.Writer, revision string) plumelog.StructuredLogger {
	logger := plumelog.NewLogger(plumelog.LoggerConfig{Format: plumelog.LoggerFormatJSON, Output: output})
	if models.ValidBuildRevision(revision) {
		return logger.WithFields(plumelog.Fields{"controller_revision": revision})
	}
	return logger
}

func inventoryDispatchLogger(logger plumelog.StructuredLogger) func(controller.DispatchObservation) {
	return func(event controller.DispatchObservation) {
		message := controller.InventoryDispatchEvent
		if event.Kind == controller.WorkloadWatchScheduleKind {
			message = controller.WorkloadWatchDispatchEvent
		}
		fields := plumelog.Fields{
			"schema_version": 1, "tenant": event.Tenant, "account": event.Account,
			"provider": event.Provider, "region": event.Region, "kind": event.Kind, "schedule_id": event.ScheduleID, "fence": event.Fence,
			"due_at": event.DueAt.Format(time.RFC3339Nano), "claimed_at": event.ClaimedAt.Format(time.RFC3339Nano),
			"due_wait_ms": max(0, event.ClaimedAt.Sub(event.DueAt).Milliseconds()),
		}
		if event.CredentialRevision > 0 && !event.ScheduleActivatedAt.IsZero() {
			fields["credential_revision"] = event.CredentialRevision
			fields["schedule_activated_at"] = event.ScheduleActivatedAt.Format(time.RFC3339Nano)
		}
		logger.Info(message, fields)
	}
}

func workloadWatchRoundLogger(logger plumelog.StructuredLogger) func(controller.WorkloadWatchRoundObservation) {
	return func(event controller.WorkloadWatchRoundObservation) {
		fields := plumelog.Fields{
			"schema_version": 1, "tenant": event.Tenant, "account": event.Account, "provider": event.Provider,
			"schedule_id": event.ScheduleID, "fence": event.Fence, "finished_at": event.FinishedAt.Format(time.RFC3339Nano),
		}
		if event.CommittedBy.IsZero() {
			logger.Warn(controller.WorkloadWatchRoundUnconfirmedEvent, fields)
			return
		}
		fields["committed_by"] = event.CommittedBy.Format(time.RFC3339Nano)
		if event.Outcome == "failure" || event.Outcome == "throttled" {
			fields["outcome"] = event.Outcome
			logger.Info(controller.WorkloadWatchRoundFailedEvent, fields)
			return
		}
		if event.Snapshot != nil {
			fields["snapshot_id"] = event.Snapshot.ID
			fields["snapshot_observed_at"] = event.Snapshot.ObservedAt.UTC().Format(time.RFC3339Nano)
			fields["workload_identities_sha256"] = event.Snapshot.IdentitiesSHA256
			if version := event.Snapshot.ClusterVersion; version.Version != "" {
				version.ObservedAt = version.ObservedAt.UTC()
				fields["cluster_version"] = version
			}
		}
		logger.Info(controller.WorkloadWatchRoundEvent, fields)
	}
}

func InventoryScheduleExecutor(db *sql.DB, profiles map[string]string, transport http.RoundTripper) controller.Execute {
	return InventoryScheduleExecutorWithScanObserver(db, profiles, transport, nil)
}

func InventoryScheduleExecutorWithScanObserver(db *sql.DB, profiles map[string]string, transport http.RoundTripper,
	observe func(inventory.ScanObservation),
) controller.Execute {
	return func(ctx context.Context, task controller.Task) (controller.Publish, error) {
		path := profiles[task.CredentialRef]
		if path == "" {
			return nil, errors.New("controller profile unavailable")
		}
		switch task.ScheduleKind {
		case controller.NodeScheduleKind:
			return prepareScheduledSiteNodes(ctx, db, task, path)
		case controller.ClaimScheduleKind:
			return prepareScheduledSiteClaims(ctx, db, task, path)
		case controller.ServiceScheduleKind:
			return prepareScheduledSiteServices(ctx, db, task, path)
		case controller.IngressScheduleKind:
			return prepareScheduledSiteIngresses(ctx, db, task, path)
		case controller.NamespacePolicyScheduleKind:
			return prepareScheduledSiteNamespacePolicies(ctx, db, task, path)
		case controller.WorkloadPolicyScheduleKind:
			return prepareScheduledSiteWorkloadPolicies(ctx, db, task, path)
		case controller.VolumeSnapshotScheduleKind:
			return prepareScheduledSiteVolumeSnapshots(ctx, db, task, path)
		case controller.StorageClassScheduleKind:
			return prepareScheduledSiteStorageClasses(ctx, db, task, path)
		case controller.NetworkPolicyScheduleKind:
			return prepareScheduledSiteNetworkPolicies(ctx, db, task, path)
		case controller.NodePoolScheduleKind:
			return prepareScheduledNodePools(ctx, db, task, path, transport)
		case controller.WorkloadScheduleKind, controller.WorkloadWatchScheduleKind:
			return prepareScheduledWorkloads(ctx, db, task, path)
		case controller.BucketEncryptionScheduleKind, controller.BucketVersioningScheduleKind, controller.BucketACLScheduleKind, controller.BucketPublicAccessBlockScheduleKind, controller.BucketReplicationScheduleKind, controller.BucketLifecycleScheduleKind, controller.BucketRetentionScheduleKind:
			return prepareScheduledBucketSetting(ctx, db, task, path, transport)
		case controller.CacheBackupScheduleKind, controller.DatabaseBackupScheduleKind, controller.DatabaseRestoreWindowScheduleKind:
			return prepareScheduledBackupObservation(ctx, db, task, path, transport)
		}
		switch task.Provider {
		case provider.KubernetesSite:
			client, err := connectScheduledKubernetesSite(ctx, db, task, path)
			if err != nil {
				return nil, err
			}
			defer client.CloseIdleConnections()
			return nil, scanScheduledInventory(ctx, inventory.NewStore(db).WithScanObserver(observe), task, client)
		case awsec2.Name, openstack.Name:
			return nil, scanScheduledHybridCloud(ctx, db, task, path, transport)
		case provider.Redfish:
			return nil, scanScheduledRedfish(ctx, db, task, path, transport)
		case provider.VSphere:
			return nil, scanScheduledVSphere(ctx, db, task, path, transport)
		case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
			return nil, scanScheduledPublicCloud(ctx, db, task, path, transport, observe)
		default:
			return nil, errors.New("controller provider unavailable")
		}
	}
}

func scanScheduledPublicCloud(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper,
	observe func(inventory.ScanObservation),
) error {
	budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
	client, err := connectScheduledPublicCloud(ctx, db, task, path, transport, budget)
	if err != nil {
		return err
	}
	store := inventory.NewStore(db).WithScanObserver(observe)
	return scanScheduledInventory(ctx, store, task, scheduledDiscovery{Discovery: client, budget: budget})
}

func scanScheduledInventory(ctx context.Context, store inventory.Store, task controller.Task, reader provider.Discovery) error {
	claim, err := store.ClaimScheduled(ctx, task.Key, 10*time.Minute, task.CredentialRevision, task.Lease)
	if err != nil {
		return err
	}
	return ScanInventoryPages(ctx, store, claim, reader)
}

func MigrateController(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := controller.Migrate(ctx, db); err != nil {
		return errors.New("inventory schedule migration failed")
	}
	return nil
}

func connectScheduledPublicCloud(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper, budget *scheduledReadBudget) (*publiccloud.Client, error) {
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	binding, err := scheduledCloudBinding(ctx, db, task, profile.Ref)
	if err != nil {
		return nil, err
	}
	if !profile.MatchesCredential(binding.CredentialRef, binding.Revision) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	client, err := publiccloud.ConnectWithReadBudget(ctx, binding.Provider, profile.Config, transport, budget.check)
	if err != nil {
		return nil, err
	}
	if client.Identity() != binding.RemoteIdentity {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	return client, nil
}

func scheduledCloudBinding(ctx context.Context, db *sql.DB, task controller.Task, ref string) (identity.CloudAccountBinding, error) {
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, task.Key.Tenant, task.Key.Account)
	if err != nil || (binding.Mode != "read_only" && binding.Mode != "write_enabled") ||
		binding.Provider != task.Provider || binding.Revision != task.CredentialRevision ||
		task.CredentialRef == "" || binding.CredentialRef != task.CredentialRef || ref != task.CredentialRef ||
		binding.RemoteIdentity == "" {
		return identity.CloudAccountBinding{}, inventory.ErrStale
	}
	return binding, nil
}

func verifyScheduledProfile(ctx context.Context, db *sql.DB, task controller.Task, ref, expected string) error {
	binding, err := scheduledCloudBinding(ctx, db, task, ref)
	if err != nil {
		return err
	}
	if binding.RemoteIdentity != expected {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	return nil
}
