package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type CacheBackupEvidenceIntent struct {
	Product            string `json:"product"`
	OwnershipRevision  int64  `json:"ownership_revision"`
	CredentialRevision int64  `json:"credential_revision"`
}

func (i CacheBackupEvidenceIntent) APIVersion(vendor, assetID string) string {
	if i.OwnershipRevision <= 0 || i.CredentialRevision <= 0 || i.Product != provider.CacheBackupProduct(vendor) {
		return ""
	}
	return provider.CacheBackupAPIVersion(vendor, assetID)
}

func (v CacheBackupView) EvidenceFingerprint(requestID string) string {
	jobs, files := slices.Clone(v.ProviderJobIDs), slices.Clone(v.BackupFileIDs)
	slices.Sort(jobs)
	slices.Sort(files)
	fields := []string{v.Product, v.BackupID, v.ProviderVariant, requestID, strings.Join(jobs, ","), strings.Join(files, ",")}
	digest := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(digest[:])
}

func (v CacheBackupView) Receipt(requestID string) provider.CacheBackupReceipt {
	return provider.CacheBackupReceipt{RequestID: requestID, JobIDs: v.ProviderJobIDs, Variant: v.ProviderVariant}
}

func (v CacheBackupView) ValidEvidence(vendor, requestID string) bool {
	if vendor == provider.AlibabaECS {
		switch v.ProviderVariant {
		case "Ecs/cluster", "Machine/cluster", "Ecs/standard", "Machine/standard", "Ecs/rwsplit", "Machine/rwsplit":
		default:
			return false
		}
		return requestIDPattern.MatchString(requestID) && provider.ValidAlibabaCacheBackupJobs(v.ProviderJobIDs) &&
			provider.ValidAlibabaCacheBackupFiles(v.BackupFileIDs) && (v.BackupID == "" || provider.ValidCacheBackupID(vendor, v.BackupID))
	}
	if v.ProviderVariant != "" || len(v.ProviderJobIDs) != 0 || len(v.BackupFileIDs) != 0 || !provider.ValidCacheBackupID(vendor, v.BackupID) {
		return false
	}
	switch vendor {
	case provider.HuaweiECS:
		return requestID == "" || requestID == v.BackupID
	case provider.TencentCVM:
		_, task := provider.TencentCacheBackupTaskID(requestID)
		return requestID == "" || task
	default:
		return false
	}
}

type CacheBackupEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, AssetID string
	Intent                   *CacheBackupView
	Change                   provider.CacheBackupCreate
	RequestID                string
	Lifecycle                OperationEvidenceLifecycle
	principal                string
	membershipRevision       int64
}

func (t CacheBackupEvidenceTarget) Matches(other CacheBackupEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	leftIntent, rightIntent := t.Intent, other.Intent
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	t.Intent, other.Intent = nil, nil
	return t == other && left.SameEvents(right) && leftIntent.CacheBackupEvidenceIntent == rightIntent.CacheBackupEvidenceIntent &&
		leftIntent.BackupID == rightIntent.BackupID && leftIntent.ProviderVariant == rightIntent.ProviderVariant &&
		slices.Equal(leftIntent.ProviderJobIDs, rightIntent.ProviderJobIDs) && slices.Equal(leftIntent.BackupFileIDs, rightIntent.BackupFileIDs)
}

func (s Store) ReadCacheBackupEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (CacheBackupEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return CacheBackupEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *CacheBackupEvidenceTarget) error {
		return readCacheBackupEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readCacheBackupEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *CacheBackupEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID int64
	var vendor string
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,COALESCE(o.provider_request_id,''),i.provider,i.marker
		FROM cmp_instance_operations AS o JOIN cmp_cache_backup_intents AS i USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,'cache-instance','succeeded',$5)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id`,
		actor.Tenant, actor.Project, id, createCacheBackup, CacheBackupObserved).
		Scan(&target.Account, &target.Region, &target.AssetID, &scopeID, &target.RequestID, &vendor, &target.Change.Marker)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	stored, err := readCacheBackupIntent(ctx, tx, id)
	if err != nil {
		return err
	}
	target.Intent = stored
	target.Change.ID = target.AssetID
	asset, err := inventory.ReadManagedServiceObservationTarget(ctx, tx, actor, target.Account, target.Region, target.AssetID, provider.CacheInstance)
	if err != nil {
		return err
	}
	if asset.ScopeID != scopeID || asset.Provider != vendor || asset.OwnershipRevision != stored.OwnershipRevision ||
		asset.CredentialRevision != stored.CredentialRevision || !target.Change.ValidFor(vendor) ||
		stored.APIVersion(vendor, target.AssetID) == "" || !stored.ValidEvidence(vendor, target.RequestID) {
		return identity.ErrAccountStale
	}
	if err := checkCacheBackupTarget(ctx, tx, asset, target.AssetID); err != nil {
		return err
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
