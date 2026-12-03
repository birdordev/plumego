package operations

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

const NodeDrainEvidenceVersion = 1

type NodeDrainEvidencePlan struct {
	provider.NodeDrainTarget
	Fingerprint        string    `json:"fingerprint"`
	Snapshot           string    `json:"snapshot"`
	OwnershipRevision  int64     `json:"ownership_revision,string"`
	CredentialRevision int64     `json:"credential_revision,string"`
	KubernetesVersion  string    `json:"kubernetes_version"`
	VersionObservedAt  time.Time `json:"version_observed_at"`
}

type NodeDrainEvidenceLifecycle struct {
	Approval OperationEvent `json:"approval"`
	Dispatch OperationEvent `json:"dispatch"`
	Complete OperationEvent `json:"complete"`
}

func (l NodeDrainEvidenceLifecycle) Valid(id string) bool {
	approval, dispatch, complete := l.Approval, l.Dispatch, l.Complete
	return approval.Status == "queued" && dispatch.Status == "applying" && complete.Status == "succeeded" &&
		approval.Sequence > 0 && approval.Sequence < dispatch.Sequence && dispatch.Sequence < complete.Sequence &&
		!approval.RecordedAt.IsZero() && !dispatch.RecordedAt.Before(approval.RecordedAt) && !complete.RecordedAt.Before(dispatch.RecordedAt) &&
		approval.CursorFingerprint == approval.CursorFingerprintFor(id) && dispatch.CursorFingerprint == dispatch.CursorFingerprintFor(id) &&
		complete.CursorFingerprint == complete.CursorFingerprintFor(id)
}

type nodeDrainEvidenceBinding struct {
	Binding                  identity.CloudAccountBinding
	Account, Region, Cluster string
	Plan                     NodeDrainEvidencePlan
	Lifecycle                NodeDrainEvidenceLifecycle
	InventoryVersion         inventory.ClusterVersionObservation
	principal                string
	membershipRevision       int64
}

type NodeDrainEvidenceTarget struct {
	nodeDrainEvidenceBinding
	Steps []NodeDrainStep
}

func (r NodeDrainEvidenceTarget) Matches(other NodeDrainEvidenceTarget) bool {
	return r.nodeDrainEvidenceBinding == other.nodeDrainEvidenceBinding && slices.Equal(r.Steps, other.Steps)
}

type NodeDrainEvidenceReport struct {
	Version              int                                 `json:"version"`
	Tenant               string                              `json:"tenant"`
	Project              string                              `json:"project"`
	Operation            string                              `json:"operation_id"`
	Provider             string                              `json:"provider"`
	Account              string                              `json:"account"`
	Region               string                              `json:"region"`
	Cluster              string                              `json:"cluster_id"`
	Plan                 NodeDrainEvidencePlan               `json:"node_drain"`
	Steps                []NodeDrainStep                     `json:"steps"`
	Lifecycle            NodeDrainEvidenceLifecycle          `json:"lifecycle"`
	InventoryVersion     inventory.ClusterVersionObservation `json:"cluster_version"`
	KubernetesGitVersion string                              `json:"kubernetes_git_version,omitempty"`
	BuildRevision        string                              `json:"build_revision"`
	StartedAt            time.Time                           `json:"started_at"`
	CheckedAt            time.Time                           `json:"checked_at"`
	Observation          *provider.NodeDrainObservation      `json:"observation,omitempty"`
	Failure              provider.FailureKind                `json:"failure,omitempty"`
	Passed               bool                                `json:"passed"`
}

func (s Store) ReadNodeDrainEvidenceTarget(ctx context.Context, token string, project identity.Scope, id string) (NodeDrainEvidenceTarget, error) {
	if !operationKey.MatchString(id) {
		return NodeDrainEvidenceTarget{}, ErrInvalid
	}
	var target NodeDrainEvidenceTarget
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, project, identity.Manage)
		if err != nil {
			return err
		}
		var revision int64
		err = tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.credential_revision
			FROM cmp_instance_operations AS o JOIN cmp_node_drain_intents AS d USING(operation_id)
			JOIN cmp_instance_operation_approvals AS a USING(operation_id)
			WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
			  AND (o.action,o.resource_kind,o.status,o.outcome_reason)=('drain-node','kubernetes-cluster','succeeded',$4)
			  AND a.decision='approve' AND a.reviewer_id<>o.principal_id AND d.plan_verified_at IS NOT NULL
			  AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer
				WHERE (newer.scope_id,newer.external_id)=(o.scope_id,o.external_id)
				  AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
				  AND newer.status IN ('queued','applying','observing','succeeded','needs_review')
				  AND (EXISTS (SELECT 1 FROM cmp_node_scheduling_intents AS n WHERE (n.operation_id,n.uid)=(newer.operation_id,d.node_uid))
					OR EXISTS (SELECT 1 FROM cmp_node_drain_intents AS n WHERE (n.operation_id,n.node_uid)=(newer.operation_id,d.node_uid))))`,
			actor.Tenant, actor.Project, id, NodeDrainObserved).Scan(&target.Account, &target.Region, &target.Cluster, &revision)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		return readNodeDrainEvidenceScope(ctx, tx, actor, id, revision, &target)
	})
	if err != nil {
		return NodeDrainEvidenceTarget{}, err
	}
	return target, nil
}

func readNodeDrainEvidenceScope(ctx context.Context, tx *sql.Tx, actor identity.Scope, id string, revision int64, target *NodeDrainEvidenceTarget) error {
	intent, err := readNodeDrainIntent(ctx, tx, id, false)
	if err != nil {
		return err
	}
	if !intent.Valid() || !nodeDrainFingerprint.MatchString(intent.Fingerprint) ||
		!provider.ValidKubernetesGitVersion(intent.KubernetesVersion) || intent.VersionObservedAt.IsZero() {
		return ErrInvalid
	}
	scope, err := inventory.PreviewNodeDrainTarget(ctx, tx, actor, target.Account, target.Region, target.Cluster, "", intent.NodeDrainTarget)
	if err != nil {
		return err
	}
	if scope.ScopeID != intent.scopeID || scope.OwnershipRevision != intent.OwnershipRevision || scope.CredentialRevision != revision {
		return identity.ErrAccountStale
	}
	target.principal, target.membershipRevision = actor.Principal, scope.MembershipRevision
	binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	if binding.Revision != revision || binding.Provider != provider.KubernetesSite {
		return identity.ErrAccountStale
	}
	target.Binding = binding
	version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, scope, target.Cluster)
	if err != nil {
		return err
	}
	if version.Version != intent.KubernetesVersion || version.ObservedAt.Before(intent.VersionObservedAt) {
		return identity.ErrAccountStale
	}
	target.InventoryVersion = version
	target.Plan = NodeDrainEvidencePlan{NodeDrainTarget: intent.NodeDrainTarget, Fingerprint: intent.Fingerprint, Snapshot: intent.Snapshot,
		OwnershipRevision: intent.OwnershipRevision, CredentialRevision: revision,
		KubernetesVersion: intent.KubernetesVersion, VersionObservedAt: intent.VersionObservedAt}
	target.Lifecycle, err = readNodeDrainEvidenceLifecycle(ctx, tx, id)
	if err != nil {
		return err
	}
	if intent.VersionObservedAt.After(target.Lifecycle.Approval.RecordedAt) {
		return identity.ErrAccountStale
	}
	target.Steps, err = readNodeDrainSteps(ctx, tx, id)
	if err != nil {
		return err
	}
	if !ValidNodeDrainEvidenceSteps(target.Plan.NodeDrainTarget, target.Lifecycle, target.Steps) {
		return ErrConflict
	}
	return nil
}
