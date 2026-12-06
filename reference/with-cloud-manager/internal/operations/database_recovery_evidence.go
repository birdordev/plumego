package operations

import (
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

const DatabaseRecoveryEvidenceVersion = 1

type DatabaseRecoveryEvidenceIntent struct {
	Engine                  string `json:"engine"`
	TargetID                string `json:"target_id"`
	TargetRegion            string `json:"target_region"`
	SpecSHA256              string `json:"spec_sha256"`
	OwnershipRevision       int64  `json:"ownership_revision"`
	CredentialRevision      int64  `json:"credential_revision"`
	TargetOwnershipRevision int64  `json:"target_ownership_revision"`
}

func (i DatabaseRecoveryEvidenceIntent) APIVersion(vendor, sourceID string) string {
	if i.OwnershipRevision <= 0 || i.CredentialRevision <= 0 || i.TargetOwnershipRevision <= 0 ||
		i.TargetID == sourceID || !provider.ValidDatabaseRecoveryInstanceID(vendor, i.Engine, i.TargetID) {
		return ""
	}
	return provider.DatabaseRecoveryAPIVersion(vendor, i.Engine, sourceID)
}

func DatabaseRecoverySpecSHA256(spec provider.DatabaseRecovery) (string, error) {
	spec.RestoreTime = spec.RestoreTime.UTC()
	data, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (i DatabaseRecoveryEvidenceIntent) ReadbackFingerprint(requestID string) string {
	digest := sha256.Sum256([]byte(strings.Join([]string{i.SpecSHA256, i.TargetRegion, i.TargetID, requestID}, "\x00")))
	return hex.EncodeToString(digest[:])
}

type DatabaseRecoveryEvidenceReport struct {
	Version             int                            `json:"version"`
	Passed              bool                           `json:"passed"`
	Tenant              string                         `json:"tenant"`
	Project             string                         `json:"project"`
	Operation           string                         `json:"operation"`
	Provider            string                         `json:"provider"`
	ProviderAPIVersion  string                         `json:"provider_api_version"`
	Account             string                         `json:"account"`
	Region              string                         `json:"region"`
	AssetID             string                         `json:"asset_id"`
	Intent              DatabaseRecoveryEvidenceIntent `json:"database_recovery"`
	Lifecycle           OperationEvidenceLifecycle     `json:"lifecycle"`
	BuildRevision       string                         `json:"build_revision"`
	StartedAt           time.Time                      `json:"started_at"`
	CheckedAt           time.Time                      `json:"checked_at"`
	ReadbackFingerprint string                         `json:"readback_fingerprint,omitempty"`
	Failure             provider.FailureKind           `json:"failure,omitempty"`
}

type DatabaseRecoveryEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, AssetID string
	Spec                     provider.DatabaseRecovery
	Receipt                  provider.LaunchReceipt
	Product                  string
	Intent                   DatabaseRecoveryEvidenceIntent
	Lifecycle                OperationEvidenceLifecycle
	dependencies             [3]int64
	principal                string
	membershipRevision       int64
}

func (t DatabaseRecoveryEvidenceTarget) Matches(other DatabaseRecoveryEvidenceTarget) bool {
	return t.Binding == other.Binding && t.Account == other.Account && t.Region == other.Region && t.AssetID == other.AssetID &&
		t.Intent == other.Intent && t.Receipt == other.Receipt && t.Product == other.Product && t.Lifecycle.SameEvents(other.Lifecycle) &&
		t.dependencies == other.dependencies && t.principal == other.principal && t.membershipRevision == other.membershipRevision
}

func (s Store) ReadDatabaseRecoveryEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (DatabaseRecoveryEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return DatabaseRecoveryEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *DatabaseRecoveryEvidenceTarget) error {
		return readDatabaseRecoveryEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readDatabaseRecoveryEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *DatabaseRecoveryEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID, registeredScopeID int64
	var spec, dependencies []byte
	intent := &target.Intent
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
		COALESCE(o.provider_request_id,''),i.provider_resource_id,COALESCE(i.registered_scope_id,0),i.spec,i.dependency_revisions
		FROM cmp_instance_operations AS o JOIN cmp_database_recovery_intents AS i USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,'database-instance','succeeded',$5)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id`,
		actor.Tenant, actor.Project, id, recoverDatabaseInstance, DatabaseRecoveryObserved).
		Scan(&target.Account, &target.Region, &target.AssetID, &scopeID, &intent.OwnershipRevision, &intent.CredentialRevision,
			&target.Receipt.RequestID, &target.Receipt.ResourceID, &registeredScopeID, &spec, &dependencies)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(spec, &target.Spec); err != nil {
		return err
	}
	source, err := inventory.ReadManagedServiceObservationTarget(ctx, tx, actor, target.Account, target.Region, target.AssetID, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	intent.Engine, intent.TargetID, intent.TargetRegion = target.Spec.RecoveryEngine(), target.Receipt.ResourceID, target.Spec.TargetRegion(target.Region)
	if source.ScopeID != scopeID || source.OwnershipRevision != intent.OwnershipRevision || source.CredentialRevision != intent.CredentialRevision ||
		!target.Spec.ValidFor(source.Provider) || target.Spec.SourceID != target.AssetID ||
		!ValidDatabaseRecoveryEvidenceReceipt(source.Provider, target.Spec, target.Receipt.RequestID) {
		return identity.ErrAccountStale
	}
	destination, err := inventory.ReadManagedServiceObservationTarget(ctx, tx, actor, target.Account, intent.TargetRegion, intent.TargetID, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	intent.TargetOwnershipRevision = destination.OwnershipRevision
	if destination.Provider != source.Provider || destination.CredentialRevision != intent.CredentialRevision || intent.APIVersion(source.Provider, target.AssetID) == "" {
		return identity.ErrAccountStale
	}
	if target.Spec.DestinationID != "" {
		if intent.TargetID != target.Spec.DestinationID || registeredScopeID != 0 {
			return identity.ErrAccountStale
		}
		if _, err := validateExistingDatabaseRecoveryPlacement(ctx, tx, source, destination, target.Spec, false); err != nil {
			return err
		}
	} else {
		if registeredScopeID != destination.ScopeID || source.ScopeID != destination.ScopeID {
			return identity.ErrAccountStale
		}
		if err := json.Unmarshal(dependencies, &target.dependencies); err != nil {
			return err
		}
		actual, err := inventory.ReadDatabaseRecoveryPlacement(ctx, tx, actor, target.Account, target.Region, source, target.Spec)
		if err != nil {
			return err
		}
		if actual != target.dependencies {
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
	}
	details, err := inventory.DatabaseBackupMutationTarget(ctx, tx, destination, intent.TargetID)
	if err != nil {
		return err
	}
	if details.Engine != intent.Engine || !provider.SupportsDatabaseRecovery(destination.Provider, details) {
		return identity.ErrAccountStale
	}
	target.Product = details.Product
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if target.Binding.OwnerProject != actor.Project || target.Binding.Revision != intent.CredentialRevision ||
		target.Binding.Provider != source.Provider || target.Binding.RemoteIdentity == "" {
		return identity.ErrAccountStale
	}
	intent.SpecSHA256, err = DatabaseRecoverySpecSHA256(target.Spec)
	if err != nil {
		return err
	}
	target.principal, target.membershipRevision = actor.Principal, source.MembershipRevision
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	return err
}

func ValidDatabaseRecoveryEvidenceReceipt(vendor string, spec provider.DatabaseRecovery, requestID string) bool {
	return requestIDPattern.MatchString(requestID) ||
		(requestID == "" && vendor == provider.TencentCVM && spec.RecoveryEngine() == "mysql" && spec.BackupID == "")
}
