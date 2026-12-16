package delivery

import (
	"context"
	"path/filepath"
)

// FetchPVCFileBackup stages a pinned offsite PVC backup in the recovery repository.
// It does not access the Kubernetes API or write to the destination claim.
func FetchPVCFileBackup(ctx context.Context, profilePath, transferPath string) (SnapshotTransferReceipt, error) {
	var profile PVCFileProfile
	if err := readPVCFileProfile(profilePath, &profile); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	target, ok := profile.transferClaim(true)
	if !ok || !namePattern.MatchString(profile.Name) || !namePattern.MatchString(profile.BackupID) ||
		!validUnitPath(profile.Mount) || profile.Mount == "/" || privateDirectory(profile.Repository) != nil ||
		!disjointSnapshotLocations(profile.Repository, profile.Mount) || profile.Kubernetes.IdentityUID != target.ClusterUID {
		return SnapshotTransferReceipt{}, errPVCFiles
	}
	if actual, err := filepath.EvalSymlinks(profile.Repository); err != nil || actual != profile.Repository {
		return SnapshotTransferReceipt{}, errPVCFiles
	}
	transfer, err := loadFetchTransfer(ctx, transferPath, profile.ManifestSHA)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if transfer.Repository != profile.Repository || transfer.BackupID != profile.BackupID {
		return SnapshotTransferReceipt{}, errPVCFiles
	}
	return transfer.fetch(ctx, profile.ManifestSHA, profile.checkSnapshotSource)
}
