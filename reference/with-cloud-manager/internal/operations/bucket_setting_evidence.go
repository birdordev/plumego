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

const BucketSettingEvidenceVersion = 1

type BucketSettingBinding struct {
	OwnershipRevision  int64 `json:"ownership_revision"`
	CredentialRevision int64 `json:"credential_revision"`
}

type BucketSettingEvidenceIntent struct {
	BucketSettingBinding
	Location string `json:"location"`
	Current  string `json:"current_state"`
	Target   string `json:"target_state"`
}

func BucketSettingObservedReason(action string) string {
	switch action {
	case setBucketVersioning:
		return bucketVersioningObserved
	case enableBucketEncryption:
		return bucketEncryptionObserved
	case enableBucketPublicAccessBlock:
		return bucketPublicAccessBlockEvent + "_observed"
	default:
		return ""
	}
}

func BucketSettingEvidenceProtocol(vendor string) string {
	switch vendor {
	case provider.TencentCVM:
		return "cos-xml"
	case provider.AlibabaECS:
		return "oss-rest"
	case provider.HuaweiECS:
		return "obs-rest"
	default:
		return ""
	}
}

func (i BucketSettingEvidenceIntent) Valid(vendor, action, asset string) bool {
	if BucketSettingEvidenceProtocol(vendor) == "" || i.Location == "" || i.Location == provider.ObjectBucketGlobalScope ||
		i.CredentialRevision <= 0 || i.OwnershipRevision <= 0 || !provider.ValidBucketSettingAssetID(asset) {
		return false
	}
	switch action {
	case setBucketVersioning:
		change := provider.BucketVersioningChange{ID: asset, Location: i.Location,
			Current: provider.BucketVersioning(i.Current), Target: provider.BucketVersioning(i.Target)}
		return change.Valid()
	case enableBucketEncryption:
		return provider.BucketEncryption(i.Current) == provider.BucketEncryptionUnconfigured && provider.BucketEncryption(i.Target) == provider.BucketEncryptionAES256
	case enableBucketPublicAccessBlock:
		return provider.BucketPublicAccessBlock(i.Current).CanEnable(vendor) && provider.BucketPublicAccessBlock(i.Target) == provider.BucketPublicAccessBlockEnabled
	default:
		return false
	}
}

func (op Operation) BucketSettingEvidenceIntent() BucketSettingEvidenceIntent {
	if op.BucketSettingBinding == nil {
		return BucketSettingEvidenceIntent{}
	}
	intent := BucketSettingEvidenceIntent{BucketSettingBinding: *op.BucketSettingBinding}
	switch op.Action {
	case setBucketVersioning:
		if v := op.BucketVersioningIntent; v != nil {
			intent.Location, intent.Current, intent.Target = v.Location, string(v.Current), string(v.Target)
		}
	case enableBucketEncryption:
		if v := op.BucketEncryptionIntent; v != nil {
			intent.Location, intent.Current, intent.Target = v.Location, string(v.Current), string(v.Target)
		}
	case enableBucketPublicAccessBlock:
		if v := op.BucketPublicAccessBlockIntent; v != nil {
			intent.Location, intent.Current, intent.Target = v.Location, string(v.Current), string(v.Target)
		}
	}
	return intent
}

type BucketSettingEvidenceTarget struct {
	Binding                           identity.CloudAccountBinding
	Action, Account, AssetID, Receipt string
	Intent                            BucketSettingEvidenceIntent
	Lifecycle                         OperationEvidenceLifecycle
	principal                         string
	membershipRevision                int64
}

func (t BucketSettingEvidenceTarget) Matches(other BucketSettingEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	return t == other && left.Approval.CursorFingerprint == right.Approval.CursorFingerprint &&
		left.Dispatch.CursorFingerprint == right.Dispatch.CursorFingerprint && left.Complete.CursorFingerprint == right.Complete.CursorFingerprint
}

type BucketSettingEvidenceReport struct {
	Version            int                         `json:"version"`
	Tenant             string                      `json:"tenant"`
	Project            string                      `json:"project"`
	Operation          string                      `json:"operation_id"`
	Action             string                      `json:"action"`
	Provider           string                      `json:"provider"`
	ProviderAPIVersion string                      `json:"provider_api_version"`
	Account            string                      `json:"account"`
	AssetID            string                      `json:"asset_id"`
	Intent             BucketSettingEvidenceIntent `json:"bucket_setting"`
	ReceiptSHA256      string                      `json:"provider_receipt_sha256,omitempty"`
	Lifecycle          OperationEvidenceLifecycle  `json:"lifecycle"`
	BuildRevision      string                      `json:"build_revision"`
	StartedAt          time.Time                   `json:"started_at"`
	CheckedAt          time.Time                   `json:"checked_at"`
	ObservedState      string                      `json:"observed_state,omitempty"`
	Failure            provider.FailureKind        `json:"failure,omitempty"`
	Passed             bool                        `json:"passed"`
}

func (s Store) ReadBucketSettingEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (BucketSettingEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return BucketSettingEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *BucketSettingEvidenceTarget) error {
		return readBucketSettingEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readBucketSettingEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *BucketSettingEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID int64
	var op Operation
	var binding BucketSettingBinding
	err = tx.QueryRowContext(ctx, `SELECT o.action,o.account_id,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
		COALESCE(o.provider_request_id,''),o.outcome_reason FROM cmp_instance_operations AS o
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.region,o.resource_kind,o.status)=('global','object-bucket','succeeded')
		  AND o.action IN ($4,$5,$6) AND a.decision='approve' AND a.reviewer_id<>o.principal_id
		  AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer
		    WHERE (newer.scope_id,newer.external_id,newer.action)=(o.scope_id,o.external_id,o.action)
		      AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
		      AND newer.status IN ('queued','applying','observing','succeeded','needs_review'))`,
		actor.Tenant, actor.Project, id, setBucketVersioning, enableBucketEncryption, enableBucketPublicAccessBlock).
		Scan(&op.Action, &target.Account, &target.AssetID, &scopeID, &binding.OwnershipRevision, &binding.CredentialRevision, &target.Receipt, &op.OutcomeReason)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	if op.OutcomeReason != BucketSettingObservedReason(op.Action) {
		return ErrConflict
	}
	op.BucketSettingBinding = &binding
	switch op.Action {
	case setBucketVersioning:
		op.BucketVersioningIntent, err = readBucketVersioningIntent(ctx, tx, id)
	case enableBucketEncryption:
		op.BucketEncryptionIntent, err = readBucketEncryptionIntent(ctx, tx, id)
	case enableBucketPublicAccessBlock:
		op.BucketPublicAccessBlockIntent, err = readBucketPublicAccessBlockIntent(ctx, tx, id)
	}
	if err != nil {
		return err
	}
	asset, err := inventory.ReadBucketObservationTarget(ctx, tx, actor, target.Account, target.AssetID)
	if err != nil {
		return err
	}
	target.Action, target.Intent = op.Action, op.BucketSettingEvidenceIntent()
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if asset.ScopeID != scopeID || asset.OwnershipRevision != binding.OwnershipRevision || asset.CredentialRevision != binding.CredentialRevision ||
		target.Binding.Revision != binding.CredentialRevision || target.Binding.Provider != asset.Provider || target.Binding.RemoteIdentity == "" ||
		!target.Intent.Valid(asset.Provider, target.Action, target.AssetID) {
		return identity.ErrAccountStale
	}
	target.principal, target.membershipRevision = actor.Principal, asset.MembershipRevision
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	return err
}
