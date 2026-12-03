package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func readWorkloadAdmissionVersion(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, asset string) (inventory.ClusterVersionObservation, error) {
	version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, target, asset)
	if err == nil && target.Provider == provider.KubernetesSite &&
		(!provider.ValidKubernetesGitVersion(version.Version) || version.ObservedAt.IsZero()) {
		return inventory.ClusterVersionObservation{}, identity.ErrAccountStale
	}
	return version, err
}

func checkWorkloadAdmissionVersion(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, asset, expected string) error {
	if expected == "" {
		return nil
	}
	version, err := readWorkloadAdmissionVersion(ctx, tx, target, asset)
	if err == nil && version.Version != expected {
		return identity.ErrAccountStale
	}
	return err
}
