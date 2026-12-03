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

const NodeSchedulingEvidenceVersion = 1

type NodeSchedulingEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, Cluster string
	Intent                   NodeSchedulingIntent
	Lifecycle                OperationEvidenceLifecycle
	InventoryVersion         inventory.ClusterVersionObservation
	principal                string
	membershipRevision       int64
}

func (t NodeSchedulingEvidenceTarget) Matches(other NodeSchedulingEvidenceTarget) bool {
	left, right := t.Lifecycle, other.Lifecycle
	t.Lifecycle, other.Lifecycle = OperationEvidenceLifecycle{}, OperationEvidenceLifecycle{}
	return t == other && left.Approval.CursorFingerprint == right.Approval.CursorFingerprint &&
		left.Dispatch.CursorFingerprint == right.Dispatch.CursorFingerprint && left.Complete.CursorFingerprint == right.Complete.CursorFingerprint
}

type NodeSchedulingEvidenceReport struct {
	Version              int                                 `json:"version"`
	Tenant               string                              `json:"tenant"`
	Project              string                              `json:"project"`
	Operation            string                              `json:"operation_id"`
	Provider             string                              `json:"provider"`
	Account              string                              `json:"account"`
	Region               string                              `json:"region"`
	Cluster              string                              `json:"cluster_id"`
	Intent               NodeSchedulingIntent                `json:"node_scheduling"`
	Lifecycle            OperationEvidenceLifecycle          `json:"lifecycle"`
	InventoryVersion     inventory.ClusterVersionObservation `json:"cluster_version"`
	KubernetesGitVersion string                              `json:"kubernetes_git_version,omitempty"`
	BuildRevision        string                              `json:"build_revision"`
	StartedAt            time.Time                           `json:"started_at"`
	CheckedAt            time.Time                           `json:"checked_at"`
	Observation          *provider.NodeSchedulingObservation `json:"observation,omitempty"`
	WorkloadRecovery     []NodeRecoveryObservation           `json:"workload_recovery,omitempty"`
	Failure              provider.FailureKind                `json:"failure,omitempty"`
	Passed               bool                                `json:"passed"`
}

func (s Store) ReadNodeSchedulingEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (NodeSchedulingEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return NodeSchedulingEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *NodeSchedulingEvidenceTarget) error {
		return readNodeSchedulingEvidenceTarget(ctx, tx, token, project, id, target)
	})
}

func (s Store) NodeSchedulingEvidenceReadGuard(project identity.Scope, token string, id string, target NodeSchedulingEvidenceTarget) func(context.Context, bool) error {
	return kubernetesInspectionReadGuard(s.db, project.Tenant, target.Account, target.Region, target.Binding,
		func(ctx context.Context, tx *sql.Tx, current *NodeSchedulingEvidenceTarget) error {
			return readNodeSchedulingEvidenceTarget(ctx, tx, token, project, id, current)
		}, target.Matches)
}

func readNodeSchedulingEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, id string, target *NodeSchedulingEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id
		FROM cmp_instance_operations AS o JOIN cmp_node_scheduling_intents AS n USING(operation_id)
		JOIN cmp_instance_operation_approvals AS a USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=('set-node-scheduling','kubernetes-cluster','succeeded',$4)
		  AND a.decision='approve' AND a.reviewer_id<>o.principal_id
		  AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer
			WHERE (newer.scope_id,newer.external_id)=(o.scope_id,o.external_id)
			  AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
			  AND newer.status IN ('queued','applying','observing','succeeded','needs_review')
			  AND (EXISTS (SELECT 1 FROM cmp_node_scheduling_intents AS later WHERE (later.operation_id,later.uid)=(newer.operation_id,n.uid))
				OR EXISTS (SELECT 1 FROM cmp_node_drain_intents AS later WHERE (later.operation_id,later.node_uid)=(newer.operation_id,n.uid))))`,
		actor.Tenant, actor.Project, id, NodeSchedulingObserved).Scan(&target.Account, &target.Region, &target.Cluster)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	return readNodeSchedulingEvidenceBinding(ctx, tx, actor, id, target)
}

func readNodeSchedulingEvidenceBinding(ctx context.Context, tx *sql.Tx, actor identity.Scope, id string, target *NodeSchedulingEvidenceTarget) error {
	row, err := readNodeSchedulingIntent(ctx, tx, id)
	if err != nil {
		return err
	}
	if !row.Valid() || !provider.ValidKubernetesGitVersion(row.KubernetesVersion) || row.VersionObservedAt.IsZero() {
		return ErrConflict
	}
	node := provider.NodeDrainTarget{UID: row.UID, Name: row.Name}
	scope, err := inventory.PreviewSiteNodeTarget(ctx, tx, actor, target.Account, target.Region, target.Cluster, "", node)
	if err != nil {
		return err
	}
	if scope.ScopeID != row.scopeID || scope.OwnershipRevision != row.OwnershipRevision || scope.CredentialRevision != row.CredentialRevision {
		return identity.ErrAccountStale
	}
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if target.Binding.Provider != provider.KubernetesSite || target.Binding.Revision != row.CredentialRevision {
		return identity.ErrAccountStale
	}
	target.InventoryVersion, err = inventory.ReadWorkloadScaleClusterVersion(ctx, tx, scope, target.Cluster)
	if err != nil {
		return err
	}
	if target.InventoryVersion.Version != row.KubernetesVersion || target.InventoryVersion.ObservedAt.Before(row.VersionObservedAt) {
		return identity.ErrAccountStale
	}
	target.Lifecycle, err = readOperationEvidenceLifecycle(ctx, tx, id)
	if err != nil {
		return err
	}
	if row.VersionObservedAt.After(target.Lifecycle.Approval.RecordedAt) {
		return ErrConflict
	}
	target.Intent = row.NodeSchedulingIntent
	target.principal, target.membershipRevision = actor.Principal, scope.MembershipRevision
	return nil
}
