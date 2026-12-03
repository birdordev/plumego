package operations

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type WorkloadScalePreview struct {
	Binding        identity.CloudAccountBinding
	Change         provider.WorkloadScaleChange
	ClusterVersion inventory.ClusterVersionObservation
	actor          string
	target         inventory.MutationTarget
}

type WorkloadScalePreflightReport struct {
	Version              int                                  `json:"version"`
	Tenant               string                               `json:"tenant"`
	Project              string                               `json:"project"`
	Provider             string                               `json:"provider"`
	Account              string                               `json:"account"`
	Region               string                               `json:"region"`
	Cluster              string                               `json:"cluster_id"`
	Snapshot             string                               `json:"snapshot"`
	CredentialRevision   int64                                `json:"credential_revision"`
	OwnershipRevision    int64                                `json:"ownership_revision"`
	ClusterVersion       *inventory.ClusterVersionObservation `json:"cluster_version,omitempty"`
	KubernetesGitVersion string                               `json:"kubernetes_git_version,omitempty"`
	Change               WorkloadScalePreflightChange         `json:"workload_scale"`
	BuildRevision        string                               `json:"build_revision,omitempty"`
	CheckedAt            time.Time                            `json:"checked_at"`
	Passed               bool                                 `json:"passed"`
	Check                string                               `json:"check"`
	Failure              provider.FailureKind                 `json:"failure,omitempty"`
}

type WorkloadScalePreflightChange struct {
	provider.WorkloadScaleTarget
	Current *int `json:"current_replicas"`
	Desired *int `json:"replicas"`
}

func (c WorkloadScalePreflightChange) Matches(change provider.WorkloadScaleChange) bool {
	return c.Current != nil && *c.Current == change.Current && c.Desired != nil && *c.Desired == change.Desired &&
		c.WorkloadScaleTarget == change.WorkloadScaleTarget
}

func (s Store) ReadWorkloadScalePreview(ctx context.Context, token string, project identity.Scope, revision int64, input WorkloadScaleInput) (WorkloadScalePreview, error) {
	if revision < 1 || !operationKey.MatchString(input.Account) || !operationKey.MatchString(input.Region) ||
		!operationKey.MatchString(input.AssetID) || !input.valid() {
		return WorkloadScalePreview{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, preview *WorkloadScalePreview) error {
		return readWorkloadScalePreview(ctx, tx, token, project, revision, input, preview)
	})
}

func (s Store) WorkloadScalePreviewReadGuard(project identity.Scope, token string, revision int64, input WorkloadScaleInput, target WorkloadScalePreview) func(context.Context, bool) error {
	return kubernetesInspectionReadGuard(s.db, project.Tenant, input.Account, input.Region, target.Binding,
		func(ctx context.Context, tx *sql.Tx, current *WorkloadScalePreview) error {
			return readWorkloadScalePreview(ctx, tx, token, project, revision, input, current)
		}, func(current WorkloadScalePreview) bool { return current == target })
}

func readWorkloadScalePreview(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, revision int64, input WorkloadScaleInput, preview *WorkloadScalePreview) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	target, item, err := inventory.PreviewWorkloadScaleTarget(ctx, tx, actor, input.Account, input.Region,
		input.AssetID, input.Snapshot, input.WorkloadScaleTarget)
	if err != nil {
		return err
	}
	if target.OwnershipRevision != revision {
		return identity.ErrAccountStale
	}
	if !provider.SupportsWorkloadOperations(target.Provider) || item.Desired == nil {
		return ErrInvalid
	}
	change := provider.WorkloadScaleChange{WorkloadScaleTarget: input.WorkloadScaleTarget, Current: *item.Desired, Desired: *input.Replicas}
	if !change.Valid() {
		return ErrInvalid
	}
	binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, input.Account)
	if err != nil {
		return err
	}
	version, err := readWorkloadAdmissionVersion(ctx, tx, target, input.AssetID)
	if err != nil {
		return err
	}
	*preview = WorkloadScalePreview{Binding: binding, Change: change, ClusterVersion: version, actor: actor.Principal, target: target}
	return nil
}
