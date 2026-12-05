package operations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
	"github.com/birdordev/plumego/x/messaging/mq"
	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

const ObservationWorkerMigration = "0139_operation_observation_worker"
const WorkerRotationMigration = "0175_operation_worker_rotation"
const WorkerPoolsMigration = "0176_operation_worker_pools"
const WorkerPoolRotationMigration = "0354_operation_worker_pool_rotation"

const topic = "cmp.instance.v1"

var (
	ErrInvalid  = errors.New("invalid instance action")
	ErrConflict = errors.New("instance action conflicts with an operation")
	ErrQuota    = errors.New("active operation quota exceeded")
)

var operationKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$`)

type Input struct {
	Account        string `json:"account"`
	Region         string `json:"region"`
	AssetID        string `json:"asset_id"`
	Action         string `json:"action"`
	VolumeID       string `json:"volume_id,omitempty"`
	VolumeRevision int64  `json:"volume_revision,omitempty"`
	Device         string `json:"device,omitempty"`
	GuestUnmounted bool   `json:"guest_unmounted,omitempty"`
}

type Operation struct {
	RolloutBinding                  *OperationRolloutBinding       `json:"rollout_binding,omitempty"`
	PowerCorrectionIntent           *PowerCorrectionIntent         `json:"power_correction_intent,omitempty"`
	BareMetalPowerAdmission         *BareMetalChangeAdmission      `json:"bare_metal_power_admission,omitempty"`
	BareMetalPXEAdmission           *BareMetalChangeAdmission      `json:"bare_metal_pxe_admission,omitempty"`
	BareMetalDeployment             *BareMetalDeploymentView       `json:"bare_metal_deployment,omitempty"`
	InstanceRetirementIntent        *InstanceRetirementView        `json:"instance_retirement_intent,omitempty"`
	CacheRenameIntent               *CacheRenameView               `json:"cache_rename_intent,omitempty"`
	DatabaseBackupIntent            *DatabaseBackupView            `json:"database_backup_intent,omitempty"`
	CacheBackupIntent               *CacheBackupView               `json:"cache_backup_intent,omitempty"`
	CacheRecoveryIntent             *CacheRecoveryView             `json:"cache_recovery_intent,omitempty"`
	VolumeReleaseIntent             *VolumeReleaseView             `json:"volume_release_intent,omitempty"`
	VolumeCreationIntent            *provider.VolumeSpec           `json:"volume_creation_intent,omitempty"`
	BucketEncryptionIntent          *BucketEncryptionView          `json:"bucket_encryption_intent,omitempty"`
	BucketPublicAccessBlockIntent   *BucketPublicAccessBlockView   `json:"bucket_public_access_block_intent,omitempty"`
	BucketVersioningIntent          *BucketVersioningView          `json:"bucket_versioning_intent,omitempty"`
	InstanceResizeIntent            *InstanceResizeView            `json:"instance_resize_intent,omitempty"`
	VolumeResizeIntent              *VolumeResizeView              `json:"volume_resize_intent,omitempty"`
	DatabaseRenameIntent            *DatabaseRenameView            `json:"database_rename_intent,omitempty"`
	DatabaseRecoveryIntent          *DatabaseRecoveryView          `json:"database_recovery_intent,omitempty"`
	WorkloadScaleIntent             *provider.WorkloadScaleChange  `json:"workload_scale_intent,omitempty"`
	WorkloadScaleAdmission          *WorkloadScaleAdmission        `json:"workload_scale_admission,omitempty"`
	NodeDrainIntent                 *NodeDrainIntent               `json:"node_drain_intent,omitempty"`
	NodeSchedulingIntent            *NodeSchedulingIntent          `json:"node_scheduling_intent,omitempty"`
	WorkloadRestartIntent           *WorkloadRestartIntent         `json:"workload_restart_intent,omitempty"`
	CronJobSuspensionIntent         *CronJobSuspensionIntent       `json:"cronjob_suspension_intent,omitempty"`
	ID                              string                         `json:"id"`
	Account                         string                         `json:"account"`
	Region                          string                         `json:"region"`
	AssetID                         string                         `json:"asset_id"`
	ResourceKind                    provider.Kind                  `json:"resource_kind"`
	VolumeID                        string                         `json:"volume_id,omitempty"`
	Device                          string                         `json:"device,omitempty"`
	Action                          string                         `json:"action"`
	Status                          string                         `json:"status"`
	CreatedAt                       time.Time                      `json:"created_at"`
	UpdatedAt                       *time.Time                     `json:"updated_at,omitempty"`
	OutcomeReason                   string                         `json:"outcome_reason,omitempty"`
	ProviderRequestID               string                         `json:"provider_request_id,omitempty"`
	ReplayWorkerRevision            string                         `json:"replay_worker_revision,omitempty"`
	DispatchReplayed                bool                           `json:"dispatch_replayed,omitempty"`
	QueueIssueReason                string                         `json:"queue_issue_reason,omitempty"`
	CanRetryDeletionObservation     bool                           `json:"can_retry_deletion_observation,omitempty"`
	RequiresDeletionDiskObservation bool                           `json:"requires_deletion_disk_observation,omitempty"`
	CanRetryPowerObservation        bool                           `json:"can_retry_power_observation,omitempty"`
	CanRetryVolumeObservation       bool                           `json:"can_retry_volume_observation,omitempty"`
	CanCancelBeforeDispatch         bool                           `json:"can_cancel_before_dispatch,omitempty"`
	ApprovalExpiresAt               *time.Time                     `json:"approval_expires_at,omitempty"`
	CatalogTemplate                 string                         `json:"catalog_template,omitempty"`
	CatalogVersion                  int64                          `json:"catalog_version,omitempty"`
	TicketPolicyRevision            int64                          `json:"ticket_policy_revision,string,omitempty"`
	NetworkIntent                   *NetworkSpecView               `json:"network_intent,omitempty"`
	SnapshotIntent                  *SnapshotSpecView              `json:"snapshot_intent,omitempty"`
	ImageCopyIntent                 *ImageCopyView                 `json:"image_copy_intent,omitempty"`
	ImageCreationIntent             *ImageCreationView             `json:"image_creation_intent,omitempty"`
	NetworkDeletionIntent           *NetworkDeletionView           `json:"network_deletion_intent,omitempty"`
	DNSRecordCreationIntent         *DNSRecordCreationView         `json:"dns_record_creation_intent,omitempty"`
	DNSRecordDeletionIntent         *DNSRecordDeletionView         `json:"dns_record_deletion_intent,omitempty"`
	DNSRecordUpdateIntent           *DNSRecordUpdateView           `json:"dns_record_update_intent,omitempty"`
	DNSRecordStatusIntent           *DNSRecordStatusView           `json:"dns_record_status_intent,omitempty"`
	LoadBalancerBackendAttachIntent *LoadBalancerBackendAttachView `json:"load_balancer_backend_attach_intent,omitempty"`
	LoadBalancerBackendDetachIntent *LoadBalancerBackendDetachView `json:"load_balancer_backend_detach_intent,omitempty"`
	LoadBalancerBackendWeightIntent *LoadBalancerBackendWeightView `json:"load_balancer_backend_weight_intent,omitempty"`
	LoadBalancerRenameIntent        *LoadBalancerRenameView        `json:"load_balancer_rename_intent,omitempty"`
	ImageDeletionIntent             *ImageDeletionView             `json:"image_deletion_intent,omitempty"`
	SnapshotRestoreIntent           *SnapshotRestoreSpecView       `json:"snapshot_restore_intent,omitempty"`
}

type NetworkSpecView struct {
	provider.NetworkSpec
	ParentRevision int64  `json:"parent_revision"`
	AssetRevision  int64  `json:"asset_revision,omitempty"`
	PublicAddress  string `json:"public_address,omitempty"`
	PortID         string `json:"port_id,omitempty"`
}

type Store struct {
	connectWorkloadScaler    ConnectWorkloadScaler
	connectWorkloadRestarter ConnectWorkloadRestarter
	connectCronJobSuspender  ConnectCronJobSuspender
	connectNodeDrainer       ConnectNodeDrainer
	connectNodeScheduler     ConnectNodeScheduler
	connectBudgeted          ConnectBudgetedOperator
	powerObservation         *powerOperationObservation
	readBudget               *operationReadBudget
	meterSiteReads           bool
	db                       *sql.DB
	queue                    *mqstore.SQLStore
	observationOnly          bool
	rotateTenants            bool
	workerTenant             string
	workerPool               string
	dispatchRevision         string
}

func NewStore(db *sql.DB) Store {
	return (Store{db: db}).withWorkerQueue()
}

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

func Migrate(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, "0010_instance_operations", "0010_instance_operations.sql", "queue.sql"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0011_operation_worker"); err != nil {
		return err
	}
	if err := migrateResolution(ctx, db); err != nil {
		return err
	}
	if err := migrateApproval(ctx, db); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0014_instance_deletion"); err != nil {
		return err
	}
	if err := migrateCreation(ctx, db); err != nil {
		return err
	}
	if err := migrateVolume(ctx, db); err != nil {
		return err
	}
	if err := migrateOutbox(ctx, db); err != nil {
		return err
	}
	if err := migrateNetwork(ctx, db); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0021_security_group_creation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0022_operation_queries"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0023_operation_batches"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0026_instance_catalog"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0031_security_group_rules"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0032_security_rule_revocation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0033_subnet_zone"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0037_elastic_ip_creation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0038_elastic_ip_release"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0039_elastic_ip_binding"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0042_snapshot_creation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0043_snapshot_deletion"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0044_snapshot_restore"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0045_snapshot_rollback"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0046_image_deletion"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0049_image_creation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0051_image_copy"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0052_network_deletion"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0053_security_group_deletion"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0055_network_deletion_backfill"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0059_load_balancer_rename"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0061_load_balancer_listener_rename"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0062_load_balancer_target_group_rename"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0064_load_balancer_backend_weight"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0065_load_balancer_backend_detach"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0066_load_balancer_backend_attach"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0070_load_balancer_change_backfill"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0072_dns_record_status"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0074_dns_record_creation"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0075_dns_record_deletion"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0091_workload_scale"); err != nil {
		return err
	}
	if err := migrateChangeTickets(ctx, db); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0104_database_rename"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0107_instance_retirement"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0109_cache_rename"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ObservationWorkerMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, EffectIDMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, TerminalEventTimeMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, OperationRolloutMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, FirstLeaseMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, QueueSnapshotMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, QueueFindingsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ObservationQueueRepairMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PowerObservationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AccountCooldownMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkerRotationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkerPoolsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkerPoolRotationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DispatchBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, KubernetesSiteOperationReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, dbschema.CloudReadBudgetMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PowerCorrectionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ApprovalDeadlineMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DispatchRevisionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RolloutCopyPairsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DeletionObservationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, VolumeObservationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RetirementEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DeletionPreservationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, TencentRetirementEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0208_change_ticket_dispatch_receipts"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, HuaweiDeletionPreservationMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RecoveryFenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RecoveryProofMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0233_terminal_delivery_body"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0234_event_delivery_lanes"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, "0236_event_receiver_turns"); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ConsecutiveEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, LaunchNetworkPolicyMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, OperationPowerEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ExpiredDispatchLeaseMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishPowerEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RedfishPXEEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadHPAPreflightEvidenceMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadScaleAdmissionMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkloadScaleZeroMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlibabaClassicListenerRenameMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlibabaClassicTargetGroupRenameMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlibabaClassicBackendWeightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlibabaClassicBackendDetachMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, AlibabaClassicBackendAttachMigration)
}

const operationFields = "operation_id,account_id,region,COALESCE(external_id,''),action,status,created_at,updated_at,COALESCE(outcome_reason,''),COALESCE(provider_request_id,''),COALESCE(volume_id,''),device,resource_kind,COALESCE(catalog_id,''),COALESCE(catalog_version,0),COALESCE(ticket_policy_revision,0)"

func scanOperation(row interface{ Scan(...any) error }, op *Operation, tail ...any) error {
	fields := []any{&op.ID, &op.Account, &op.Region, &op.AssetID, &op.Action, &op.Status, &op.CreatedAt, &op.UpdatedAt, &op.OutcomeReason, &op.ProviderRequestID, &op.VolumeID, &op.Device, &op.ResourceKind, &op.CatalogTemplate, &op.CatalogVersion, &op.TicketPolicyRevision}
	return row.Scan(append(fields, tail...)...)
}

func operationActor(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope, permission identity.Permission) (identity.Scope, error) {
	auth := identity.NewStore(tx)
	actor, err := auth.AuthenticateRequest(ctx, token)
	if err != nil {
		return identity.Scope{}, err
	}
	if actor.Tenant != scope.Tenant {
		return identity.Scope{}, identity.ErrForbidden
	}
	actor.Project = scope.Project
	_, err = auth.AuthorizeProject(ctx, actor, permission)
	return actor, err
}

func lockProjectRole(ctx context.Context, tx *sql.Tx, actor identity.Scope, id, role string) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT m.revision FROM cmp_memberships AS m
		JOIN cmp_principals AS p USING (tenant_id,principal_id)
		WHERE (m.tenant_id,m.project_id,m.principal_id)=($1,$2,$3)
		  AND m.active AND p.active AND m.role=$4 FOR SHARE OF m,p`,
		actor.Tenant, actor.Project, id, role).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		err = identity.ErrForbidden
	}
	return revision, err
}

func (s Store) Get(ctx context.Context, token string, scope identity.Scope, id string) (Operation, error) {
	var op Operation
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		var requester string
		var destination, source RolloutVersion
		err = scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+`,principal_id,
			(SELECT expires_at FROM cmp_operation_approval_deadlines WHERE operation_id=$3),
			replay.replayed_at IS NOT NULL,COALESCE(replay.replay_worker_revision,''),
			COALESCE(o.rollout_revisions[1],0),o.credential_revision,COALESCE(o.rollout_revisions[2],0)
			FROM cmp_instance_operations AS o LEFT JOIN LATERAL (
				SELECT replayed_at,replay_worker_revision FROM cmp_instance_launches WHERE operation_id=o.operation_id
			) AS replay ON true WHERE (tenant_id,project_id,operation_id)=($1,$2,$3)`,
			actor.Tenant, actor.Project, id), &op, &requester, &op.ApprovalExpiresAt, &op.DispatchReplayed, &op.ReplayWorkerRevision,
			&destination.PolicyRevision, &destination.CredentialRevision, &source.PolicyRevision)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err == nil {
			if destination.PolicyRevision > 0 {
				op.RolloutBinding = &OperationRolloutBinding{Destination: destination}
			}
			op.QueueIssueReason, err = observationQueueIssue(ctx, tx, actor, op)
		}
		if err == nil {
			switch {
			case op.Action == "delete":
				if op.Status == "needs_review" || op.QueueIssueReason != "" {
					op.RequiresDeletionDiskObservation, err = hasDeletionPreservation(ctx, tx, op.ID)
					if err != nil {
						return err
					}
				}
				op.CanRetryDeletionObservation, err = canRetryInstanceObservation(ctx, tx, actor, op)
			case volumeAction(op.Action):
				op.CanRetryVolumeObservation, err = canRetryInstanceObservation(ctx, tx, actor, op)
			case instancePowerAction(op.Action):
				op.CanRetryPowerObservation, err = canRetryInstanceObservation(ctx, tx, actor, op)
			}
		}
		if err == nil && (op.ResourceKind == provider.SecurityGroupRule || op.ResourceKind == provider.Subnet ||
			op.ResourceKind == provider.SecurityGroup || op.ResourceKind == provider.ElasticIP) {
			var intent NetworkSpecView
			var rule []byte
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(parent_id,''),parent_revision,rule_spec,name,COALESCE(cidr::text,''),zone,
				bandwidth_mbps,address_pool,COALESCE(host(binding_address),host(release_address),''),
				CASE WHEN binding_address IS NOT NULL OR release_address IS NOT NULL THEN ownership_revision ELSE 0 END,elastic_ip_port
				FROM cmp_network_intents JOIN cmp_instance_operations USING(operation_id) WHERE operation_id=$1`, id).
				Scan(&intent.ParentID, &intent.ParentRevision, &rule, &intent.Name, &intent.CIDR, &intent.Zone,
					&intent.BandwidthMbps, &intent.AddressPool, &intent.PublicAddress, &intent.AssetRevision, &intent.PortID); err != nil {
				return err
			}
			if len(rule) != 0 {
				if err := json.Unmarshal(rule, &intent.Rule); err != nil {
					return err
				}
			}
			op.NetworkIntent = &intent
		}
		if err == nil && op.ResourceKind == provider.Snapshot {
			var intent SnapshotSpecView
			if err := tx.QueryRowContext(ctx, `SELECT i.name,i.parent_id,i.parent_revision,i.snapshot_allow_attached,i.snapshot_class,
				(o.action='rollback-snapshot' AND a.provider='huawei-ecs' AND i.snapshot_class='standard' AND COALESCE(o.provider_request_id,'')<>'')
				FROM cmp_network_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				JOIN cmp_cloud_accounts AS a USING(tenant_id,account_id) WHERE operation_id=$1`, id).
				Scan(&intent.Name, &intent.VolumeID, &intent.VolumeRevision, &intent.AllowAttached, &intent.Class, &intent.CanRetryObservation); err != nil {
				return err
			}
			op.SnapshotIntent = &intent
		}
		if err == nil && op.Action == copyImage {
			intent := ImageCopyView{ImageCopy: ImageCopy{DestinationAccount: op.Account, DestinationRegion: op.Region}}
			if err := tx.QueryRowContext(ctx, `SELECT c.source_account,c.source_region,i.parent_id,i.parent_revision,i.name,
				(a.provider<>'tencent-cvm' OR i.provider_resource_id<>''),c.source_credential_revision
				FROM cmp_network_intents AS i JOIN cmp_image_copy_intents AS c USING(operation_id)
				JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(c.tenant_id,c.source_account)
				WHERE i.operation_id=$1`, id).
				Scan(&intent.Account, &intent.Region, &intent.ImageID, &intent.SourceRevision, &intent.Name, &intent.CanRetryObservation,
					&source.CredentialRevision); err != nil {
				return err
			}
			op.ImageCopyIntent = &intent
			if op.RolloutBinding != nil {
				op.RolloutBinding.Source = source
			}
		}
		if err == nil && op.Action == createImage {
			var intent ImageCreationView
			if err := tx.QueryRowContext(ctx, `SELECT name,parent_id,parent_revision FROM cmp_network_intents WHERE operation_id=$1`, id).
				Scan(&intent.Name, &intent.InstanceID, &intent.InstanceRevision); err != nil {
				return err
			}
			op.ImageCreationIntent = &intent
		}
		if err == nil && isNetworkDeletion(op.Action) {
			var intent NetworkDeletionView
			if err := tx.QueryRowContext(ctx, `SELECT i.name,o.ownership_revision,COALESCE(d.parent_id,''),d.parent_revision,d.rule_removal_confirmed
				FROM cmp_network_deletion_intents AS d JOIN cmp_network_intents AS i USING(operation_id)
				JOIN cmp_instance_operations AS o USING(operation_id) WHERE operation_id=$1`, id).
				Scan(&intent.Name, &intent.OwnershipRevision, &intent.ParentID, &intent.ParentRevision, &intent.RuleRemovalConfirmed); err != nil {
				return err
			}
			op.NetworkDeletionIntent = &intent
		}
		if err == nil && op.Action == deleteImage {
			var intent ImageDeletionView
			if err := tx.QueryRowContext(ctx, `SELECT i.name,o.ownership_revision FROM cmp_network_intents AS i
				JOIN cmp_instance_operations AS o USING(operation_id) WHERE operation_id=$1`, id).
				Scan(&intent.Name, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.ImageDeletionIntent = &intent
		}
		if err == nil && op.Action == restoreSnapshot {
			var intent SnapshotRestoreSpecView
			if err := tx.QueryRowContext(ctx, `SELECT restore_snapshot_id,parent_id,parent_revision,snapshot_class,name,zone,
				restore_disk_type,restore_size_gib,restore_encrypted FROM cmp_network_intents WHERE operation_id=$1`, id).
				Scan(&intent.SnapshotID, &intent.VolumeID, &intent.VolumeRevision, &intent.Class, &intent.Name, &intent.Zone,
					&intent.DiskType, &intent.SizeGiB, &intent.Encrypted); err != nil {
				return err
			}
			op.SnapshotRestoreIntent = &intent
		}
		if err == nil && op.Action == retireInstance {
			var intent InstanceRetirementView
			var vendor string
			if err := tx.QueryRowContext(ctx, `SELECT i.system_disk_id,i.disk_ownership_revision,a.provider
				FROM cmp_instance_retirement_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				JOIN cmp_cloud_accounts AS a USING(tenant_id,account_id) WHERE i.operation_id=$1`, id).
				Scan(&intent.SystemDiskID, &intent.DiskOwnershipRevision, &vendor); err != nil {
				return err
			}
			if (op.Status == "needs_review" || op.QueueIssueReason != "") && canObserveRetirement(op, vendor) {
				intent.CanRetryObservation, err = instanceDispatchRecorded(ctx, tx, op.ID)
				if err != nil {
					return err
				}
			}
			op.InstanceRetirementIntent = &intent
		}
		if err == nil && op.Action == createVolume {
			var intent provider.VolumeSpec
			if err := tx.QueryRowContext(ctx, `SELECT name,zone,volume_create_type,volume_create_size_gib,volume_create_encrypted
				FROM cmp_network_intents WHERE operation_id=$1`, id).
				Scan(&intent.Name, &intent.Zone, &intent.DiskType, &intent.SizeGiB, &intent.Encrypted); err != nil {
				return err
			}
			op.VolumeCreationIntent = &intent
		}
		if err == nil && op.Action == releaseVolume {
			var intent VolumeReleaseView
			if err := tx.QueryRowContext(ctx, `SELECT i.name,i.volume_release_size_gib,o.ownership_revision
				FROM cmp_network_intents AS i JOIN cmp_instance_operations AS o USING (operation_id)
				WHERE operation_id=$1`, id).Scan(&intent.Name, &intent.SizeGiB, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.VolumeReleaseIntent = &intent
		}
		if err == nil && op.Action == enableBucketEncryption {
			intent := BucketEncryptionView{Current: provider.BucketEncryptionUnconfigured, Target: provider.BucketEncryptionAES256}
			if err := tx.QueryRowContext(ctx, `SELECT location FROM cmp_bucket_encryption_intents WHERE operation_id=$1`, op.ID).Scan(&intent.Location); err != nil {
				return err
			}
			op.BucketEncryptionIntent = &intent
		}
		if err == nil && op.Action == enableBucketPublicAccessBlock {
			intent, err := readBucketPublicAccessBlockIntent(ctx, tx, op.ID)
			if err != nil {
				return err
			}
			op.BucketPublicAccessBlockIntent = intent
		}
		if err == nil && op.Action == setBucketVersioning {
			var intent BucketVersioningView
			if err := tx.QueryRowContext(ctx, `SELECT location,current_state,target_state FROM cmp_bucket_versioning_intents
				WHERE operation_id=$1`, id).Scan(&intent.Location, &intent.Current, &intent.Target); err != nil {
				return err
			}
			op.BucketVersioningIntent = &intent
		}
		if err == nil && op.Action == resizeInstance {
			var intent InstanceResizeView
			if err := tx.QueryRowContext(ctx, `SELECT i.current_type,i.target_type,i.accept_auto_start,o.ownership_revision
				FROM cmp_instance_resize_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				WHERE operation_id=$1`, id).Scan(&intent.CurrentType, &intent.TargetType, &intent.AcceptAutoStart, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.InstanceResizeIntent = &intent
		}
		if err == nil && op.Action == resizeVolume {
			var intent VolumeResizeView
			if err := tx.QueryRowContext(ctx, `SELECT i.current_gib,i.target_gib,o.ownership_revision
				FROM cmp_volume_resize_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				WHERE operation_id=$1`, id).Scan(&intent.CurrentGiB, &intent.TargetGiB, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.VolumeResizeIntent = &intent
		}
		if err == nil && op.Action == recoverDatabaseInstance {
			var intent DatabaseRecoveryView
			var spec []byte
			err = tx.QueryRowContext(ctx, `SELECT spec,observed_at,provider_resource_id
				FROM cmp_database_recovery_intents WHERE operation_id=$1`, id).Scan(&spec, &intent.ObservedAt, &intent.TargetID)
			if err == nil {
				err = json.Unmarshal(spec, &intent.DatabaseRecovery)
			}
			intent.CanRetryObservation = intent.ValidFor(provider.TencentCVM) &&
				((intent.RecoveryEngine() == "mysql" && (intent.BackupID == "" || op.ProviderRequestID != "")) ||
					(intent.RecoveryEngine() != "mysql" && intent.TargetID != "" && op.ProviderRequestID != ""))
			op.DatabaseRecoveryIntent = &intent
		}
		if err == nil && op.Action == renameDatabaseInstance {
			var intent DatabaseRenameView
			if err := tx.QueryRowContext(ctx, `SELECT i.product,i.current_name,i.name,o.ownership_revision
				FROM cmp_database_rename_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				WHERE operation_id=$1`, id).Scan(&intent.Product, &intent.CurrentName, &intent.Name, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.DatabaseRenameIntent = &intent
		}
		if err == nil && op.Action == recoverCacheInstance {
			if op.CacheRecoveryIntent, err = readCacheRecoveryIntent(ctx, tx, id); err != nil {
				return err
			}
		}
		if err == nil && op.Action == createDatabaseBackup {
			if op.DatabaseBackupIntent, err = readDatabaseBackupIntent(ctx, tx, id); err != nil {
				return err
			}
		}
		if err == nil && op.Action == createCacheBackup {
			if op.CacheBackupIntent, err = readCacheBackupIntent(ctx, tx, id); err != nil {
				return err
			}
		}
		if err == nil && op.Action == renameCacheInstance {
			var intent CacheRenameView
			if err := tx.QueryRowContext(ctx, `SELECT i.product,i.current_name,i.name,o.ownership_revision
				FROM cmp_cache_rename_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				WHERE operation_id=$1`, id).Scan(&intent.Product, &intent.CurrentName, &intent.Name, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.CacheRenameIntent = &intent
		}
		if err == nil && isLoadBalancerRename(op.Action) {
			var intent LoadBalancerRenameView
			if err := tx.QueryRowContext(ctx, `SELECT i.product,i.current_name,i.name,i.listener_id,i.target_group_id,o.ownership_revision
				FROM cmp_load_balancer_rename_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
				WHERE operation_id=$1`, id).Scan(&intent.Product, &intent.CurrentName, &intent.Name, &intent.ListenerID, &intent.TargetGroupID, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.LoadBalancerRenameIntent = &intent
		}
		if err == nil && op.Action == setLoadBalancerBackendWeight {
			var intent LoadBalancerBackendWeightView
			if err := tx.QueryRowContext(ctx, `SELECT i.product,i.target_group_id,i.member_key,i.current_weight,i.weight,o.ownership_revision
     FROM cmp_load_balancer_backend_weight_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
     WHERE operation_id=$1`, id).Scan(&intent.Product, &intent.TargetGroupID, &intent.MemberKey, &intent.CurrentWeight, &intent.Weight, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.LoadBalancerBackendWeightIntent = &intent
		}
		if err == nil && op.Action == detachLoadBalancerBackend {
			var intent LoadBalancerBackendDetachView
			if err := tx.QueryRowContext(ctx, `SELECT i.product,i.target_group_id,i.member_key,o.ownership_revision
     FROM cmp_load_balancer_backend_detach_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
     WHERE operation_id=$1`, id).Scan(&intent.Product, &intent.TargetGroupID, &intent.MemberKey, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.LoadBalancerBackendDetachIntent = &intent
		}
		if err == nil {
			err = readDNSOperationIntent(ctx, tx, &op)
		}
		if err == nil {
			err = readKubernetesOperationIntent(ctx, tx, &op)
		}
		if err == nil && op.Action == attachLoadBalancerBackend {
			var intent LoadBalancerBackendAttachView
			if err := tx.QueryRowContext(ctx, `SELECT i.product,i.target_group_id,i.instance_id,i.instance_revision,i.port,i.member_key,o.ownership_revision
     FROM cmp_load_balancer_backend_attach_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
     WHERE operation_id=$1`, id).Scan(&intent.Product, &intent.TargetGroupID, &intent.InstanceID, &intent.InstanceRevision, &intent.Port, &intent.MemberKey, &intent.OwnershipRevision); err != nil {
				return err
			}
			op.LoadBalancerBackendAttachIntent = &intent
		}
		if err == nil && op.Action == powerOnBareMetal {
			op.BareMetalDeployment, err = bareMetalDeploymentForBoot(ctx, tx, actor, op)
		}
		if err != nil {
			return err
		}
		if err := readPowerCorrection(ctx, tx, &op); err != nil {
			return err
		}
		if err := readBareMetalChangeAdmission(ctx, tx, actor, &op); err != nil {
			return err
		}
		return setCancellationCapability(ctx, tx, actor, requester, &op)
	})
	return op, err
}

func (s Store) Submit(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input Input) (Operation, error) {
	if !operationKey.MatchString(key) || !validOperationInput(input, revision) {
		return Operation{}, ErrInvalid
	}
	data, err := json.Marshal(struct {
		Input
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(data)
	var op Operation
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.Execute)
		if err != nil {
			return err
		}
		if err := lockBudget(ctx, tx, actor); err != nil {
			return err
		}
		target, err := inventory.ResolveInstanceMutation(ctx, tx, actor, input.Account, input.Region, input.AssetID)
		if err != nil {
			return err
		}
		found, err := findReplay(ctx, tx, actor, key, digest, &op)
		if err != nil || found {
			return err
		}
		if target.OwnershipRevision != revision {
			return identity.ErrAccountStale
		}
		if !supportsInstanceAction(target.Provider, input.Action) {
			return ErrInvalid
		}
		volume, err := resolveOperationVolume(ctx, tx, actor, input, target.Provider, true)
		if err != nil {
			return err
		}
		if err := checkInstanceMutationProtection(ctx, tx, target.ScopeID, input.AssetID, input.Action); err != nil {
			return err
		}
		if err := checkBudget(ctx, tx, actor); err != nil {
			return err
		}
		return s.insert(ctx, tx, actor, input, target, volume, key, digest, &op)
	})
	if err != nil {
		return Operation{}, err
	}
	return op, nil
}

func supportsInstanceAction(name, action string) bool {
	if action == "delete" {
		return name != provider.TencentCVM
	}
	return !publicCloudProvider(name) || instancePowerAction(action) || volumeAction(action)
}

func instancePowerAction(action string) bool {
	return action == "start" || action == "stop" || action == "reboot"
}

func publicCloudProvider(name string) bool {
	switch name {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		return true
	default:
		return false
	}
}

func validOperationInput(input Input, revision int64) bool {
	return operationKey.MatchString(input.Account) && operationKey.MatchString(input.Region) &&
		operationKey.MatchString(input.AssetID) && revision > 0 && validAction(input)
}

func findReplay(ctx context.Context, tx *sql.Tx, actor identity.Scope, key string, digest [32]byte, op *Operation) (bool, error) {
	var recorded []byte
	err := scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+",request_hash FROM cmp_instance_operations WHERE (tenant_id,project_id,principal_id,idempotency_key)=($1,$2,$3,$4)", actor.Tenant, actor.Project, actor.Principal, key), op, &recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if subtle.ConstantTimeCompare(digest[:], recorded) != 1 {
		return true, ErrConflict
	}
	return true, nil
}

func lockBudget(ctx context.Context, tx *sql.Tx, actor identity.Scope) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO cmp_instance_operation_budgets (tenant_id,project_id) VALUES ($1,$2) ON CONFLICT DO NOTHING", actor.Tenant, actor.Project); err != nil {
		return err
	}
	var limit int
	return tx.QueryRowContext(ctx, "SELECT max_active FROM cmp_instance_operation_budgets WHERE tenant_id=$1 AND project_id=$2 FOR UPDATE", actor.Tenant, actor.Project).Scan(&limit)
}

const activeOperationStatuses = "('awaiting_approval','queued','applying','observing','needs_review')"

func remainingBudget(ctx context.Context, tx *sql.Tx, actor identity.Scope) (int, error) {
	var remaining int
	err := tx.QueryRowContext(ctx, `SELECT greatest(COALESCE((SELECT max_active FROM cmp_instance_operation_budgets
		WHERE (tenant_id,project_id)=($1,$2)),$3)-`+projectActiveCount+`,0)`, actor.Tenant, actor.Project, defaultProjectBudget).Scan(&remaining)
	return remaining, err
}

func checkBudget(ctx context.Context, tx *sql.Tx, actor identity.Scope) error {
	remaining, err := remainingBudget(ctx, tx, actor)
	if err == nil && remaining < 1 {
		return ErrQuota
	}
	return err
}

func (s Store) insert(ctx context.Context, tx *sql.Tx, actor identity.Scope, input Input, target, volume inventory.MutationTarget, key string, digest [32]byte, op *Operation) error {
	id := rand.Text()
	status, err := initialStatus(ctx, tx, actor, input.Action)
	if err != nil {
		return err
	}
	err = scanOperation(tx.QueryRowContext(ctx, `INSERT INTO cmp_instance_operations
		(operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,region,action,status,
		 idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,volume_scope_id,volume_id,volume_revision,device,guest_unmounted)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$15,$10,$11,$12,$13,$14,NULLIF($16::bigint,0),NULLIF($17,''),$18,$19,$20)
		ON CONFLICT DO NOTHING RETURNING `+operationFields,
		id, actor.Tenant, actor.Project, actor.Principal, target.ScopeID, input.AssetID, input.Account, input.Region, input.Action,
		key, digest[:], target.CredentialRevision, target.MembershipRevision, target.OwnershipRevision, status,
		volume.ScopeID, input.VolumeID, volume.OwnershipRevision, input.Device, input.GuestUnmounted), op)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	return s.recordSubmission(ctx, tx, actor.Tenant, *op)
}

func initialStatus(ctx context.Context, tx *sql.Tx, actor identity.Scope, action string) (string, error) {
	if action == "delete" || action == "detach-volume" || action == "create-security-group-rule" || action == createElasticIP || action == createSnapshot || action == createImage {
		return "awaiting_approval", nil
	}
	var required bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_instance_approval_rules
		WHERE tenant_id=$1 AND project_id=$2 AND action=$3)`, actor.Tenant, actor.Project, action).Scan(&required)
	if required {
		return "awaiting_approval", err
	}
	return "queued", err
}

func (s Store) recordSubmission(ctx context.Context, tx *sql.Tx, tenant string, op Operation) error {
	if err := captureRollout(ctx, tx, op.ID); err != nil {
		return err
	}
	if err := recordOperationEvent(ctx, tx, op.ID, op.Status, operationEventWrite{}); err != nil {
		return err
	}
	if op.Status == "awaiting_approval" {
		return nil
	}
	return s.enqueue(ctx, tx, tenant, op)
}

func (s Store) enqueue(ctx context.Context, tx *sql.Tx, tenant string, op Operation) error {
	stamp := op.CreatedAt
	if op.UpdatedAt != nil {
		stamp = *op.UpdatedAt
	}
	queueTopic, err := operationTaskTopic(ctx, tx, op)
	if err != nil {
		return err
	}
	return s.queue.InsertTx(ctx, tx, mq.Task{ID: op.ID, TenantID: tenant, Topic: queueTopic, Payload: []byte(op.ID),
		MaxAttempts: operationAttemptBudget(op.Action, queueTopic), AvailableAt: stamp, CreatedAt: stamp, UpdatedAt: stamp})
}
