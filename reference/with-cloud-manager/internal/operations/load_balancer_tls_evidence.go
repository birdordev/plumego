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

const LoadBalancerTLSPolicyObserved = "load_balancer_tls_policy_observed"
const LoadBalancerTLSEvidenceVersion = 1

type LoadBalancerTLSEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, Receipt string
	Change                   provider.LoadBalancerTLSPolicyChange
	OwnershipRevision        int64
	Lifecycle                OperationEvidenceLifecycle
	principal                string
	membershipRevision       int64
}

func (t LoadBalancerTLSEvidenceTarget) Matches(other LoadBalancerTLSEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	return t == other && left.Approval.CursorFingerprint == right.Approval.CursorFingerprint &&
		left.Dispatch.CursorFingerprint == right.Dispatch.CursorFingerprint && left.Complete.CursorFingerprint == right.Complete.CursorFingerprint
}

type LoadBalancerTLSEvidenceReport struct {
	Version            int                           `json:"version"`
	Tenant             string                        `json:"tenant"`
	Project            string                        `json:"project"`
	Operation          string                        `json:"operation_id"`
	Provider           string                        `json:"provider"`
	ProviderAPIVersion string                        `json:"provider_api_version"`
	Account            string                        `json:"account"`
	Region             string                        `json:"region"`
	AssetID            string                        `json:"asset_id"`
	Intent             LoadBalancerTLSPolicyView     `json:"tls_policy"`
	ReceiptSHA256      string                        `json:"provider_receipt_sha256,omitempty"`
	Lifecycle          OperationEvidenceLifecycle    `json:"lifecycle"`
	BuildRevision      string                        `json:"build_revision"`
	StartedAt          time.Time                     `json:"started_at"`
	CheckedAt          time.Time                     `json:"checked_at"`
	ObservedPolicy     *string                       `json:"observed_policy,omitempty"`
	Traffic            *LoadBalancerTLSTrafficReport `json:"traffic,omitempty"`
	Failure            provider.FailureKind          `json:"failure,omitempty"`
	Passed             bool                          `json:"passed"`
}

func (v LoadBalancerTLSPolicyView) Change(assetID string) provider.LoadBalancerTLSPolicyChange {
	change := provider.LoadBalancerTLSPolicyChange{ID: assetID, Product: v.Product, ListenerID: v.ListenerID, CurrentPolicy: v.CurrentPolicy, Policy: v.Policy}
	if v.TencentTLS != nil {
		change.TencentTLS = *v.TencentTLS
	}
	return change
}

func (t LoadBalancerTLSEvidenceTarget) Intent() LoadBalancerTLSPolicyView {
	c := t.Change
	view := LoadBalancerTLSPolicyView{ListenerID: c.ListenerID, Product: c.Product, CurrentPolicy: c.CurrentPolicy, Policy: c.Policy,
		OwnershipRevision: t.OwnershipRevision, CredentialRevision: t.Binding.Revision}
	if c.Product == "tencent-clb" {
		view.TencentTLS = &c.TencentTLS
	}
	return view
}

func (s Store) ReadLoadBalancerTLSEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (LoadBalancerTLSEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return LoadBalancerTLSEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *LoadBalancerTLSEvidenceTarget) error {
		return readLoadBalancerTLSEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func readLoadBalancerTLSEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *LoadBalancerTLSEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	var scopeID, credentialRevision int64
	change := &target.Change
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.scope_id,o.ownership_revision,o.credential_revision,
      COALESCE(o.provider_request_id,''),i.listener_id,i.product,i.current_policy,i.policy,i.tls_protocols,i.tls_ciphers
    FROM cmp_instance_operations AS o JOIN cmp_load_balancer_tls_intents AS i USING(operation_id)
    JOIN cmp_instance_operation_approvals AS a USING(operation_id)
    WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
      AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,'load-balancer','succeeded',$5)
      AND a.decision='approve' AND a.reviewer_id<>o.principal_id
      AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer JOIN cmp_load_balancer_tls_intents AS ni USING(operation_id)
        WHERE (newer.scope_id,newer.external_id,ni.listener_id)=(o.scope_id,o.external_id,i.listener_id)
          AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
          AND newer.status IN ('queued','applying','observing','succeeded','needs_review'))`,
		actor.Tenant, actor.Project, id, setLoadBalancerTLSPolicy, LoadBalancerTLSPolicyObserved).Scan(&target.Account, &target.Region, &change.ID, &scopeID,
		&target.OwnershipRevision, &credentialRevision, &target.Receipt, &change.ListenerID, &change.Product, &change.CurrentPolicy, &change.Policy,
		&change.TencentTLS.Protocols, &change.TencentTLS.Ciphers)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	scope, err := inventory.ReadLoadBalancerObservationTarget(ctx, tx, actor, target.Account, target.Region, change.ID)
	if err != nil {
		return err
	}
	if scope.ScopeID != scopeID || scope.OwnershipRevision != target.OwnershipRevision || scope.CredentialRevision != credentialRevision {
		return identity.ErrAccountStale
	}
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if target.Binding.Revision != credentialRevision || target.Binding.Provider != scope.Provider || target.Binding.RemoteIdentity == "" || !change.ValidFor(scope.Provider) {
		return identity.ErrAccountStale
	}
	target.principal, target.membershipRevision = actor.Principal, scope.MembershipRevision
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	return err
}
