package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const ManagedRenameEvidenceVersion = 1

type ManagedRenameView struct {
	Product            string `json:"product"`
	CurrentName        string `json:"current_name"`
	Name               string `json:"name"`
	OwnershipRevision  int64  `json:"ownership_revision"`
	CredentialRevision int64  `json:"credential_revision"`
}

func (v ManagedRenameView) DatabaseChange(id string) provider.DatabaseRename {
	return provider.DatabaseRename{ID: id, Product: v.Product, CurrentName: v.CurrentName, Name: v.Name}
}

func (v ManagedRenameView) CacheChange(id string) provider.CacheRename {
	return provider.CacheRename{ID: id, Product: v.Product, CurrentName: v.CurrentName, Name: v.Name}
}

func (v ManagedRenameView) ValidatedAPIVersion(kind provider.Kind, vendor, id string) string {
	if v.OwnershipRevision <= 0 || v.CredentialRevision <= 0 {
		return ""
	}
	switch kind {
	case provider.DatabaseInstance:
		change := v.DatabaseChange(id)
		if change.ValidFor(vendor) {
			return change.APIVersion()
		}
	case provider.CacheInstance:
		change := v.CacheChange(id)
		if change.ValidFor(vendor) {
			return change.APIVersion()
		}
	}
	return ""
}

func (op Operation) ManagedRenameIntent() *ManagedRenameView {
	switch op.ResourceKind {
	case provider.DatabaseInstance:
		return op.DatabaseRenameIntent
	case provider.CacheInstance:
		return op.CacheRenameIntent
	default:
		return nil
	}
}

type ManagedRenameEvidenceTarget struct {
	Binding                           identity.CloudAccountBinding
	Account, Region, AssetID, Receipt string
	Intent                            ManagedRenameView
	Lifecycle                         OperationEvidenceLifecycle
	principal                         string
	membershipRevision                int64
}

func (t ManagedRenameEvidenceTarget) Matches(other ManagedRenameEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	return t == other && left.Approval.CursorFingerprint == right.Approval.CursorFingerprint &&
		left.Dispatch.CursorFingerprint == right.Dispatch.CursorFingerprint && left.Complete.CursorFingerprint == right.Complete.CursorFingerprint
}

type ManagedRenameEvidenceReport struct {
	Version            int                        `json:"version"`
	Tenant             string                     `json:"tenant"`
	Project            string                     `json:"project"`
	Operation          string                     `json:"operation_id"`
	Provider           string                     `json:"provider"`
	ProviderAPIVersion string                     `json:"provider_api_version"`
	Account            string                     `json:"account"`
	Region             string                     `json:"region"`
	AssetID            string                     `json:"asset_id"`
	DatabaseRename     *ManagedRenameView         `json:"database_rename,omitempty"`
	CacheRename        *ManagedRenameView         `json:"cache_rename,omitempty"`
	ReceiptSHA256      string                     `json:"provider_receipt_sha256,omitempty"`
	Lifecycle          OperationEvidenceLifecycle `json:"lifecycle"`
	BuildRevision      string                     `json:"build_revision"`
	StartedAt          time.Time                  `json:"started_at"`
	CheckedAt          time.Time                  `json:"checked_at"`
	ObservedName       string                     `json:"observed_name,omitempty"`
	Failure            provider.FailureKind       `json:"failure,omitempty"`
	Passed             bool                       `json:"passed"`
}

func (r ManagedRenameEvidenceReport) RenameIntent(kind provider.Kind) *ManagedRenameView {
	if kind == provider.DatabaseInstance && r.CacheRename == nil {
		return r.DatabaseRename
	}
	if kind == provider.CacheInstance && r.DatabaseRename == nil {
		return r.CacheRename
	}
	return nil
}

func (s Store) ReadManagedRenameEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string, kind provider.Kind) (ManagedRenameEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return ManagedRenameEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *ManagedRenameEvidenceTarget) error {
		return readManagedRenameEvidenceTarget(ctx, tx, token, project, id, kind, target)
	})
}

func readManagedRenameEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, kind provider.Kind, target *ManagedRenameEvidenceTarget) error {
	var action, reason, table string
	readAsset := inventory.DatabaseRenameTarget
	switch kind {
	case provider.DatabaseInstance:
		action, reason, table = renameDatabaseInstance, DatabaseRenameObserved, "cmp_database_rename_intents"
	case provider.CacheInstance:
		action, reason, table = renameCacheInstance, CacheRenameObserved, "cmp_cache_rename_intents"
		readAsset = inventory.CacheMutationTarget
	default:
		return ErrInvalid
	}
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID int64
	intent := &target.Intent
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
		COALESCE(o.provider_request_id,''),i.product,i.current_name,i.name
		FROM cmp_instance_operations AS o JOIN `+table+` AS i USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,$5,'succeeded',$6)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id
		  AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer
		    WHERE (newer.scope_id,newer.external_id,newer.action)=(o.scope_id,o.external_id,o.action)
		      AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
		      AND (newer.status IN ('queued','applying','observing','succeeded','needs_review')
		        OR EXISTS (SELECT 1 FROM cmp_instance_operation_events AS ev WHERE ev.operation_id=newer.operation_id AND ev.status='applying')))`,
		actor.Tenant, actor.Project, id, action, kind, reason).
		Scan(&target.Account, &target.Region, &target.AssetID, &scopeID, &intent.OwnershipRevision, &intent.CredentialRevision,
			&target.Receipt, &intent.Product, &intent.CurrentName, &intent.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	asset, err := inventory.ReadManagedRenameObservationTarget(ctx, tx, actor, target.Account, target.Region, target.AssetID, kind)
	if err != nil {
		return err
	}
	if asset.ScopeID != scopeID || asset.OwnershipRevision != intent.OwnershipRevision || asset.CredentialRevision != intent.CredentialRevision ||
		intent.ValidatedAPIVersion(kind, asset.Provider, target.AssetID) == "" {
		return identity.ErrAccountStale
	}
	name, product, err := readAsset(ctx, tx, asset, target.AssetID)
	if err != nil {
		return err
	}
	if name != intent.Name || product != intent.Product {
		return identity.ErrAccountStale
	}
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if target.Binding.Revision != intent.CredentialRevision || target.Binding.Provider != asset.Provider || target.Binding.RemoteIdentity == "" {
		return identity.ErrAccountStale
	}
	target.principal, target.membershipRevision = actor.Principal, asset.MembershipRevision
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	return err
}
