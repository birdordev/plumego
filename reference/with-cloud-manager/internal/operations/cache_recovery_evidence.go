package operations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const CacheRecoveryEvidenceVersion = 1

type CacheRecoveryEvidenceIntent struct {
	Product                 string `json:"product"`
	TargetID                string `json:"target_id"`
	SpecSHA256              string `json:"spec_sha256"`
	ClassicBackupSHA256     string `json:"classic_backup_sha256,omitempty"`
	OwnershipRevision       int64  `json:"ownership_revision"`
	CredentialRevision      int64  `json:"credential_revision"`
	TargetOwnershipRevision int64  `json:"target_ownership_revision"`
}

func (i CacheRecoveryEvidenceIntent) APIVersion(vendor, sourceID string) string {
	if i.OwnershipRevision <= 0 || i.CredentialRevision <= 0 || i.TargetOwnershipRevision <= 0 ||
		i.Product != provider.CacheRecoveryProduct(vendor) || i.TargetID == sourceID || !provider.ValidCacheBackupSource(vendor, i.TargetID) {
		return ""
	}
	return provider.CacheBackupAPIVersion(vendor, sourceID)
}

func CacheRecoverySpecSHA256(spec provider.CacheRecovery) (string, error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (i CacheRecoveryEvidenceIntent) ReadbackFingerprint(requestID string) string {
	digest := sha256.Sum256([]byte(strings.Join([]string{i.SpecSHA256, i.ClassicBackupSHA256, i.TargetID, requestID}, "\x00")))
	return hex.EncodeToString(digest[:])
}

func ValidCacheRecoveryEvidenceReceipt(requestID string) bool {
	return requestID == "" || requestIDPattern.MatchString(requestID)
}

type CacheRecoveryEvidenceReport struct {
	Version             int                         `json:"version"`
	Passed              bool                        `json:"passed"`
	Tenant              string                      `json:"tenant"`
	Project             string                      `json:"project"`
	Operation           string                      `json:"operation"`
	Provider            string                      `json:"provider"`
	ProviderAPIVersion  string                      `json:"provider_api_version"`
	Account             string                      `json:"account"`
	Region              string                      `json:"region"`
	AssetID             string                      `json:"asset_id"`
	Intent              CacheRecoveryEvidenceIntent `json:"cache_recovery"`
	Lifecycle           OperationEvidenceLifecycle  `json:"lifecycle"`
	BuildRevision       string                      `json:"build_revision"`
	StartedAt           time.Time                   `json:"started_at"`
	CheckedAt           time.Time                   `json:"checked_at"`
	ReadbackFingerprint string                      `json:"readback_fingerprint,omitempty"`
	Failure             provider.FailureKind        `json:"failure,omitempty"`
}

type CacheRecoveryEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, AssetID string
	Spec                     provider.CacheRecovery
	Marker                   string
	Receipt                  provider.LaunchReceipt
	Intent                   CacheRecoveryEvidenceIntent
	Lifecycle                OperationEvidenceLifecycle
	dependencies             [3]int64
	principal                string
	membershipRevision       int64
}

func (t CacheRecoveryEvidenceTarget) Matches(other CacheRecoveryEvidenceTarget) bool {
	return t.Binding == other.Binding && t.Account == other.Account && t.Region == other.Region && t.AssetID == other.AssetID &&
		t.Intent == other.Intent && t.Receipt == other.Receipt && t.Marker == other.Marker && t.Lifecycle.SameEvents(other.Lifecycle) &&
		t.dependencies == other.dependencies && t.principal == other.principal && t.membershipRevision == other.membershipRevision
}

func (s Store) ReadCacheRecoveryEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (CacheRecoveryEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return CacheRecoveryEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *CacheRecoveryEvidenceTarget) error {
		return readCacheRecoveryEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readCacheRecoveryEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *CacheRecoveryEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID, registeredScopeID, destinationScopeID int64
	var destinationID, backupOperation string
	var consumed bool
	var spec, classicDigest []byte
	intent := &target.Intent
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
		COALESCE(o.provider_request_id,''),i.provider_resource_id,COALESCE(i.registered_scope_id,0),i.spec,i.marker,
		i.vpc_revision,i.subnet_revision,i.group_revision,i.destination_id,COALESCE(i.destination_scope_id,0),i.destination_consumed,
		COALESCE(i.classic_backup_operation_id,''),i.classic_backup_digest
		FROM cmp_instance_operations AS o JOIN cmp_cache_recovery_intents AS i USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,'cache-instance','succeeded',$5)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id`, actor.Tenant, actor.Project, id, recoverCacheInstance, CacheRecoveryObserved).
		Scan(&target.Account, &target.Region, &target.AssetID, &scopeID, &intent.OwnershipRevision, &intent.CredentialRevision,
			&target.Receipt.RequestID, &target.Receipt.ResourceID, &registeredScopeID, &spec, &target.Marker,
			&target.dependencies[0], &target.dependencies[1], &target.dependencies[2], &destinationID, &destinationScopeID, &consumed, &backupOperation, &classicDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(spec, &target.Spec); err != nil {
		return err
	}
	source, err := inventory.ReadManagedServiceObservationTarget(ctx, tx, actor, target.Account, target.Region, target.AssetID, provider.CacheInstance)
	if err != nil {
		return err
	}
	intent.TargetID, intent.Product = target.Receipt.ResourceID, provider.CacheRecoveryProduct(source.Provider)
	if source.ScopeID != scopeID || registeredScopeID != scopeID || source.OwnershipRevision != intent.OwnershipRevision ||
		source.CredentialRevision != intent.CredentialRevision || target.Marker == "" ||
		!target.Spec.ValidFor(source.Provider) || target.Spec.SourceID != target.AssetID ||
		target.Spec.BackupOperationID != backupOperation || target.Spec.DestinationID != destinationID ||
		consumed != (destinationID != "") || (consumed && destinationScopeID != registeredScopeID) ||
		!ValidCacheRecoveryEvidenceReceipt(target.Receipt.RequestID) {
		return identity.ErrAccountStale
	}
	actual, err := inventory.ReadCacheRecoveryPlacement(ctx, tx, actor, target.Account, target.Region, source, target.Spec)
	if err != nil {
		return err
	}
	if actual != target.dependencies {
		return identity.ErrAccountStale
	}
	if err := verifyCacheRecoveryEvidenceDestination(ctx, tx, actor, target, source); err != nil {
		return err
	}
	if backupOperation != "" {
		batch, digest, err := readClassicCacheRecoveryBatch(ctx, tx, actor, target.Spec, source, false, false)
		if err != nil {
			return err
		}
		if !bytes.Equal(digest[:], classicDigest) {
			return ErrConflict
		}
		target.Spec.ClassicBackup = &batch
		intent.ClassicBackupSHA256 = hex.EncodeToString(digest[:])
	}
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if target.Binding.OwnerProject != actor.Project || target.Binding.Revision != intent.CredentialRevision ||
		target.Binding.Provider != source.Provider || target.Binding.RemoteIdentity == "" {
		return identity.ErrAccountStale
	}
	intent.SpecSHA256, err = CacheRecoverySpecSHA256(target.Spec)
	if err != nil {
		return err
	}
	target.principal, target.membershipRevision = actor.Principal, source.MembershipRevision
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	return err
}

func verifyCacheRecoveryEvidenceDestination(ctx context.Context, tx *sql.Tx, actor identity.Scope,
	target *CacheRecoveryEvidenceTarget, source inventory.MutationTarget,
) error {
	intent := &target.Intent
	destination, err := inventory.ReadManagedServiceObservationTarget(ctx, tx, actor, target.Account, target.Region, intent.TargetID, provider.CacheInstance)
	if err != nil {
		return err
	}
	intent.TargetOwnershipRevision = destination.OwnershipRevision
	if destination.ScopeID != source.ScopeID || destination.Provider != source.Provider || destination.CredentialRevision != source.CredentialRevision ||
		intent.APIVersion(source.Provider, target.AssetID) == "" || (target.Spec.DestinationID != "" &&
		(intent.TargetID != target.Spec.DestinationID || intent.TargetOwnershipRevision != target.Spec.DestinationRevision)) {
		return identity.ErrAccountStale
	}
	name, product, err := inventory.CacheMutationTarget(ctx, tx, destination, intent.TargetID)
	if err != nil {
		return err
	}
	if name != target.Spec.Name || product != intent.Product {
		return identity.ErrAccountStale
	}
	var placed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_inventory_objects AS o
		CROSS JOIN LATERAL jsonb_array_elements(o.links) AS link
		WHERE (o.scope_id,o.external_id)=($1,$2)
		  AND (link->>'kind',link->>'relation',link->>'id')=('network','in_network',$3))`,
		destination.ScopeID, intent.TargetID, target.Spec.VPC).Scan(&placed)
	if err != nil {
		return err
	}
	if !placed {
		return identity.ErrAccountStale
	}
	return nil
}
