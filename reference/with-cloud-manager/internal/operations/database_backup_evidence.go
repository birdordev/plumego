package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const DatabaseBackupEvidenceVersion = 1

type DatabaseBackupEvidenceIntent struct {
	Engine             string `json:"engine"`
	OwnershipRevision  int64  `json:"ownership_revision"`
	CredentialRevision int64  `json:"credential_revision"`
}

func (i DatabaseBackupEvidenceIntent) APIVersion(vendor, assetID string) string {
	if i.OwnershipRevision <= 0 || i.CredentialRevision <= 0 {
		return ""
	}
	return provider.DatabaseBackupAPIVersion(vendor, i.Engine, assetID)
}

func (v DatabaseBackupView) Receipt(requestID string) provider.DatabaseBackupReceipt {
	return provider.DatabaseBackupReceipt{RequestID: requestID, JobID: v.ProviderJobID, BackupID: v.ProviderBackupID, Method: v.BackupMethod}
}

func (v DatabaseBackupView) EvidenceFingerprint(requestID string) string {
	fields := []string{v.Engine, v.BackupID, v.Name, v.ProviderJobID, v.ProviderBackupID, v.BackupMethod, requestID}
	digest := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(digest[:])
}

type DatabaseBackupEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, AssetID string
	Intent                   DatabaseBackupView
	Change                   provider.DatabaseBackupCreate
	Receipt                  provider.DatabaseBackupReceipt
	Lifecycle                OperationEvidenceLifecycle
	principal                string
	membershipRevision       int64
}

func (t DatabaseBackupEvidenceTarget) Matches(other DatabaseBackupEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	return t == other && left.SameEvents(right)
}

type DatabaseBackupEvidenceReport struct {
	Version            int                          `json:"version"`
	Tenant             string                       `json:"tenant"`
	Project            string                       `json:"project"`
	Operation          string                       `json:"operation_id"`
	Provider           string                       `json:"provider"`
	ProviderAPIVersion string                       `json:"provider_api_version"`
	Account            string                       `json:"account"`
	Region             string                       `json:"region"`
	AssetID            string                       `json:"asset_id"`
	Intent             DatabaseBackupEvidenceIntent `json:"database_backup"`
	BackupFingerprint  string                       `json:"backup_fingerprint,omitempty"`
	Lifecycle          OperationEvidenceLifecycle   `json:"lifecycle"`
	BuildRevision      string                       `json:"build_revision"`
	StartedAt          time.Time                    `json:"started_at"`
	CheckedAt          time.Time                    `json:"checked_at"`
	Failure            provider.FailureKind         `json:"failure,omitempty"`
	Passed             bool                         `json:"passed"`
}

func (s Store) ReadDatabaseBackupEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (DatabaseBackupEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return DatabaseBackupEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *DatabaseBackupEvidenceTarget) error {
		return readDatabaseBackupEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readDatabaseBackupEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *DatabaseBackupEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID int64
	var vendor, requestID string
	var intent DatabaseBackupView
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
		COALESCE(o.provider_request_id,''),i.provider,i.marker
		FROM cmp_instance_operations AS o JOIN cmp_database_backup_intents AS i USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,'database-instance','succeeded',$5)
		  AND (i.scope_id IS NULL OR i.scope_id=o.scope_id)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id`,
		actor.Tenant, actor.Project, id, createDatabaseBackup, DatabaseBackupObserved).
		Scan(&target.Account, &target.Region, &target.AssetID, &scopeID, &intent.OwnershipRevision, &intent.CredentialRevision,
			&requestID, &vendor, &target.Change.Marker)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	stored, err := readDatabaseBackupIntent(ctx, tx, id)
	if err != nil {
		return err
	}
	stored.OwnershipRevision, stored.CredentialRevision = intent.OwnershipRevision, intent.CredentialRevision
	target.Intent = *stored
	target.Change.ID, target.Change.Engine = target.AssetID, stored.Engine
	target.Receipt = stored.Receipt(requestID)
	asset, err := inventory.ReadManagedServiceObservationTarget(ctx, tx, actor, target.Account, target.Region, target.AssetID, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	if asset.ScopeID != scopeID || asset.Provider != vendor || asset.OwnershipRevision != stored.OwnershipRevision ||
		asset.CredentialRevision != stored.CredentialRevision || !target.Change.ValidFor(vendor) ||
		!target.Receipt.Matches(vendor, stored.Engine, stored.BackupID) {
		return identity.ErrAccountStale
	}
	details, err := inventory.DatabaseBackupMutationTarget(ctx, tx, asset, target.AssetID)
	if err != nil {
		return err
	}
	if details.Engine != stored.Engine || !provider.SupportsDatabaseBackupCreation(vendor, target.AssetID, details) {
		return identity.ErrAccountStale
	}
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if target.Binding.Revision != stored.CredentialRevision || target.Binding.Provider != vendor || target.Binding.RemoteIdentity == "" {
		return identity.ErrAccountStale
	}
	target.principal, target.membershipRevision = actor.Principal, asset.MembershipRevision
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	return err
}
