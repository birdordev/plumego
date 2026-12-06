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

const DatabaseRenameEvidenceVersion = 1

type DatabaseRenameEvidenceTarget struct {
	Binding                           identity.CloudAccountBinding
	Account, Region, AssetID, Receipt string
	Intent                            DatabaseRenameView
	Lifecycle                         OperationEvidenceLifecycle
	principal                         string
	membershipRevision                int64
}

func (t DatabaseRenameEvidenceTarget) Matches(other DatabaseRenameEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	return t == other && left.Approval.CursorFingerprint == right.Approval.CursorFingerprint &&
		left.Dispatch.CursorFingerprint == right.Dispatch.CursorFingerprint && left.Complete.CursorFingerprint == right.Complete.CursorFingerprint
}

type DatabaseRenameEvidenceReport struct {
	Version            int                        `json:"version"`
	Tenant             string                     `json:"tenant"`
	Project            string                     `json:"project"`
	Operation          string                     `json:"operation_id"`
	Provider           string                     `json:"provider"`
	ProviderAPIVersion string                     `json:"provider_api_version"`
	Account            string                     `json:"account"`
	Region             string                     `json:"region"`
	AssetID            string                     `json:"asset_id"`
	Intent             DatabaseRenameView         `json:"database_rename"`
	ReceiptSHA256      string                     `json:"provider_receipt_sha256,omitempty"`
	Lifecycle          OperationEvidenceLifecycle `json:"lifecycle"`
	BuildRevision      string                     `json:"build_revision"`
	StartedAt          time.Time                  `json:"started_at"`
	CheckedAt          time.Time                  `json:"checked_at"`
	ObservedName       string                     `json:"observed_name,omitempty"`
	Failure            provider.FailureKind       `json:"failure,omitempty"`
	Passed             bool                       `json:"passed"`
}

func (s Store) ReadDatabaseRenameEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (DatabaseRenameEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return DatabaseRenameEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *DatabaseRenameEvidenceTarget) error {
		return readDatabaseRenameEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readDatabaseRenameEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *DatabaseRenameEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID int64
	intent := &target.Intent
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
		COALESCE(o.provider_request_id,''),i.product,i.current_name,i.name
		FROM cmp_instance_operations AS o JOIN cmp_database_rename_intents AS i USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,'database-instance','succeeded',$5)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id
		  AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer
		    WHERE (newer.scope_id,newer.external_id,newer.action)=(o.scope_id,o.external_id,o.action)
		      AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
		      AND (newer.status IN ('queued','applying','observing','succeeded','needs_review')
		        OR EXISTS (SELECT 1 FROM cmp_instance_operation_events AS ev WHERE ev.operation_id=newer.operation_id AND ev.status='applying')))`,
		actor.Tenant, actor.Project, id, renameDatabaseInstance, DatabaseRenameObserved).
		Scan(&target.Account, &target.Region, &target.AssetID, &scopeID, &intent.OwnershipRevision, &intent.CredentialRevision,
			&target.Receipt, &intent.Product, &intent.CurrentName, &intent.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	asset, err := inventory.ReadDatabaseRenameObservationTarget(ctx, tx, actor, target.Account, target.Region, target.AssetID)
	if err != nil {
		return err
	}
	if asset.ScopeID != scopeID || asset.OwnershipRevision != intent.OwnershipRevision || asset.CredentialRevision != intent.CredentialRevision ||
		!intent.Change(target.AssetID).ValidFor(asset.Provider) {
		return identity.ErrAccountStale
	}
	name, product, err := inventory.DatabaseRenameTarget(ctx, tx, asset, target.AssetID)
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
