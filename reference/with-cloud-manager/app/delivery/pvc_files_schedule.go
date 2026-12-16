package delivery

import "context"

func loadScheduledPVCSource(path, id string) (scheduledSnapshotSource, error) {
	var profile PVCFileProfile
	if err := readPVCFileProfile(path, &profile); err != nil {
		return scheduledSnapshotSource{}, err
	}
	if _, ok := profile.transferClaim(false); !ok || profile.Recovery != nil || profile.ConsoleRecovery ||
		!namePattern.MatchString(profile.Name) || !safeAbsolute(profile.Repository) ||
		profile.Kubernetes.IdentityUID != profile.Source.ClusterUID {
		return scheduledSnapshotSource{}, errPVCFiles
	}
	profile.BackupID = id
	return scheduledSnapshotSource{
		repository: profile.Repository,
		name:       profile.Name,
		engineID:   profile.Source.ClusterUID,
		database:   profile.Source.binding(),
		backup: func(ctx context.Context) (SnapshotManifest, error) {
			receipt, err := profile.runTransfer(ctx, false)
			return receipt.Manifest, err
		},
	}, nil
}
