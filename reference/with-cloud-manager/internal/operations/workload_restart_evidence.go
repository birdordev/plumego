package operations

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const WorkloadRestartReportVersion = 1

type WorkloadRestartEvidenceTarget struct {
	Binding                  identity.CloudAccountBinding
	Intent                   WorkloadRestartIntent
	Account, Region, Cluster string
	CompletedAt              time.Time
	ClusterVersion           inventory.ClusterVersionObservation
	principal                string
	membershipRevision       int64
}

type WorkloadRestartEvidenceReport struct {
	Version              int                                  `json:"version"`
	Tenant               string                               `json:"tenant"`
	Project              string                               `json:"project"`
	Operation            string                               `json:"operation_id"`
	Provider             string                               `json:"provider"`
	Account              string                               `json:"account"`
	Region               string                               `json:"region"`
	Cluster              string                               `json:"cluster_id"`
	Intent               WorkloadRestartIntent                `json:"workload_restart"`
	ClusterVersion       inventory.ClusterVersionObservation  `json:"cluster_version"`
	KubernetesGitVersion string                               `json:"kubernetes_git_version,omitempty"`
	BuildRevision        string                               `json:"build_revision"`
	StartedAt            time.Time                            `json:"started_at"`
	CheckedAt            time.Time                            `json:"checked_at"`
	Observation          *provider.WorkloadRestartObservation `json:"observation,omitempty"`
	Failure              provider.FailureKind                 `json:"failure,omitempty"`
	Passed               bool                                 `json:"passed"`
}

func (s Store) ReadWorkloadRestartEvidenceTarget(ctx context.Context, token string, project identity.Scope, operation string) (WorkloadRestartEvidenceTarget, error) {
	if !operationKey.MatchString(operation) {
		return WorkloadRestartEvidenceTarget{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *WorkloadRestartEvidenceTarget) error {
		return readWorkloadRestartEvidenceTarget(ctx, tx, token, project, operation, target)
	})
}

func (s Store) WorkloadRestartEvidenceReadGuard(project identity.Scope, token string, operation string, target WorkloadRestartEvidenceTarget) func(context.Context, bool) error {
	return kubernetesInspectionReadGuard(s.db, project.Tenant, target.Account, target.Region, target.Binding,
		func(ctx context.Context, tx *sql.Tx, current *WorkloadRestartEvidenceTarget) error {
			return readWorkloadRestartEvidenceTarget(ctx, tx, token, project, operation, current)
		}, func(current WorkloadRestartEvidenceTarget) bool { return current == target })
}

func readWorkloadRestartEvidenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, operation string, target *WorkloadRestartEvidenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.updated_at
		FROM cmp_instance_operations AS o JOIN cmp_workload_restart_intents AS i USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		AND (o.action,o.resource_kind,o.status,o.outcome_reason)=($4,$5,'succeeded',$6)
		AND NOT EXISTS (SELECT 1 FROM cmp_instance_operations AS newer
			WHERE (newer.scope_id,newer.external_id)=(o.scope_id,o.external_id)
			AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
			AND newer.status IN ('applying','observing','succeeded','needs_review')
			AND (EXISTS(SELECT 1 FROM cmp_workload_scale_intents AS other
				WHERE (other.operation_id,other.uid)=(newer.operation_id,i.uid))
				OR EXISTS(SELECT 1 FROM cmp_workload_restart_intents AS other
				WHERE (other.operation_id,other.uid)=(newer.operation_id,i.uid))))`,
		actor.Tenant, actor.Project, operation, restartWorkload, provider.KubernetesCluster, WorkloadRestartConverged).
		Scan(&target.Account, &target.Region, &target.Cluster, &target.CompletedAt); err != nil {
		return err
	}
	intent, err := readWorkloadRestartIntent(ctx, tx, operation)
	if err != nil {
		return err
	}
	target.Intent, target.principal = intent.WorkloadRestartIntent, actor.Principal
	target.CompletedAt = target.CompletedAt.UTC()
	return resolveRestartEvidenceBinding(ctx, tx, actor, intent.scopeID, target)
}

func resolveRestartEvidenceBinding(ctx context.Context, tx *sql.Tx, actor identity.Scope, scopeID int64, target *WorkloadRestartEvidenceTarget) error {
	intent := target.Intent
	if !intent.Valid() || intent.VersionObservedAt.IsZero() || !provider.ValidClusterVersion(intent.KubernetesVersion) {
		return ErrInvalid
	}
	scope, item, err := inventory.PreviewWorkloadScaleTarget(ctx, tx, actor, target.Account, target.Region, target.Cluster, "", intent.WorkloadScaleTarget)
	if err != nil {
		return err
	}
	if scope.ScopeID != scopeID || scope.OwnershipRevision != intent.OwnershipRevision || scope.CredentialRevision != intent.CredentialRevision ||
		!provider.SupportsWorkloadOperations(scope.Provider) || item.Generation != intent.Generation+1 || item.Desired == nil || *item.Desired != intent.Replicas {
		return identity.ErrAccountStale
	}
	target.membershipRevision = scope.MembershipRevision
	target.Binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err != nil {
		return err
	}
	target.ClusterVersion, err = inventory.ReadWorkloadScaleClusterVersion(ctx, tx, scope, target.Cluster)
	if err != nil {
		return err
	}
	if target.ClusterVersion.Version != intent.KubernetesVersion || target.ClusterVersion.ObservedAt.Before(intent.VersionObservedAt) {
		return identity.ErrAccountStale
	}
	return nil
}
