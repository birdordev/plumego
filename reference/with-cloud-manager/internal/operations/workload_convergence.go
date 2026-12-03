package operations

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const WorkloadConvergenceReportVersion = 2

type WorkloadConvergenceTarget struct {
	Binding            identity.CloudAccountBinding
	Admission          WorkloadScaleAdmission
	Change             provider.WorkloadScaleChange
	Account            string
	Region             string
	Cluster            string
	CompletedAt        time.Time
	ClusterVersion     inventory.ClusterVersionObservation
	actor              string
	membershipRevision int64
}

type WorkloadConvergenceReport struct {
	Version              int                                 `json:"version"`
	Tenant               string                              `json:"tenant"`
	Project              string                              `json:"project"`
	Operation            string                              `json:"operation_id"`
	Provider             string                              `json:"provider"`
	Account              string                              `json:"account"`
	Region               string                              `json:"region"`
	Cluster              string                              `json:"cluster_id"`
	Admission            WorkloadScaleAdmission              `json:"admission"`
	Change               WorkloadScalePreflightChange        `json:"workload_scale"`
	ClusterVersion       inventory.ClusterVersionObservation `json:"cluster_version"`
	KubernetesGitVersion string                              `json:"kubernetes_git_version,omitempty"`
	BuildRevision        string                              `json:"build_revision"`
	StartedAt            time.Time                           `json:"started_at"`
	CheckedAt            time.Time                           `json:"checked_at"`
	Observation          *provider.WorkloadConvergence       `json:"observation,omitempty"`
	Failure              provider.FailureKind                `json:"failure,omitempty"`
	Passed               bool                                `json:"passed"`
}

func (s Store) ReadWorkloadConvergenceTarget(ctx context.Context, token string, project identity.Scope, operation string) (WorkloadConvergenceTarget, error) {
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, target *WorkloadConvergenceTarget) error {
		return readWorkloadConvergenceTarget(ctx, tx, token, project, operation, target)
	})
}

func (s Store) WorkloadConvergenceReadGuard(project identity.Scope, token string, operation string, target WorkloadConvergenceTarget) func(context.Context, bool) error {
	return kubernetesInspectionReadGuard(s.db, project.Tenant, target.Account, target.Region, target.Binding,
		func(ctx context.Context, tx *sql.Tx, current *WorkloadConvergenceTarget) error {
			return readWorkloadConvergenceTarget(ctx, tx, token, project, operation, current)
		}, func(current WorkloadConvergenceTarget) bool { return current == target })
}

func readWorkloadConvergenceTarget(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, operation string, target *WorkloadConvergenceTarget) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	op := Operation{ID: operation}
	if err := tx.QueryRowContext(ctx, `SELECT o.account_id,o.region,o.external_id,o.updated_at
		FROM cmp_instance_operations AS o JOIN cmp_workload_scale_intents AS i USING(operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		AND o.action=$4 AND o.resource_kind=$5 AND o.status='succeeded' AND o.outcome_reason='workload_scale_observed'
		AND NOT EXISTS(SELECT 1 FROM cmp_instance_operations AS newer JOIN cmp_workload_scale_intents AS other USING(operation_id)
			WHERE newer.scope_id=o.scope_id AND newer.external_id=o.external_id AND other.uid=i.uid
			AND (newer.created_at,newer.operation_id)>(o.created_at,o.operation_id)
			AND newer.status IN ('applying','observing','succeeded','needs_review'))`,
		actor.Tenant, actor.Project, operation, scaleWorkload, provider.KubernetesCluster).
		Scan(&target.Account, &target.Region, &target.Cluster, &target.CompletedAt); err != nil {
		return err
	}
	if err := readWorkloadScaleAdmission(ctx, tx, &op); err != nil {
		return err
	}
	if op.WorkloadScaleAdmission == nil || !op.WorkloadScaleIntent.Valid() || op.WorkloadScaleAdmission.KubernetesVersion == "" {
		return ErrInvalid
	}
	target.Admission, target.Change, target.actor = *op.WorkloadScaleAdmission, *op.WorkloadScaleIntent, actor.Principal
	return resolveWorkloadConvergenceBinding(ctx, tx, actor, target)
}

func resolveWorkloadConvergenceBinding(ctx context.Context, tx *sql.Tx, actor identity.Scope, target *WorkloadConvergenceTarget) error {
	scope, item, err := inventory.PreviewWorkloadScaleTarget(ctx, tx, actor, target.Account, target.Region, target.Cluster,
		"", target.Change.WorkloadScaleTarget)
	if err != nil {
		return err
	}
	if scope.OwnershipRevision != target.Admission.OwnershipRevision || scope.CredentialRevision != target.Admission.CredentialRevision ||
		!provider.SupportsWorkloadOperations(scope.Provider) || item.Desired == nil || *item.Desired != target.Change.Desired {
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
	if target.ClusterVersion.Version != target.Admission.KubernetesVersion {
		return identity.ErrAccountStale
	}
	return nil
}
