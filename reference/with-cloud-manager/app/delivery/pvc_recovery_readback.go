package delivery

import "context"

func observePVCRecovery(ctx context.Context, path, operation, fingerprint string, approved PVCRecoveryPlan) (PVCRecoveryReport, error) {
	var profile PVCFileProfile
	if err := readPVCFileProfile(path, &profile); err != nil {
		return PVCRecoveryReport{}, err
	}
	if !profile.validRecoveryConfig() || privateDirectory(profile.Mount) != nil {
		return PVCRecoveryReport{}, errPVCFiles
	}
	// The payload identity comes from the approved plan. The mounted volume
	// supplies independent evidence of the publication and the sample readback.
	plan, err := profile.recoveryIntent(approved.PayloadSHA256, approved.PayloadBytes, approved.CatalogGeneration != "")
	if err != nil {
		return PVCRecoveryReport{}, err
	}
	approved.ArchiveVerified = false
	if plan != approved {
		return PVCRecoveryReport{}, errPVCFiles
	}
	mount, verify, closeClient, err := profile.openPVCVolume(ctx, true)
	if err != nil {
		return PVCRecoveryReport{}, err
	}
	defer closeClient()
	recovery := pvcRecovery{profile: profile, plan: plan, mount: mount, verify: verify}
	return recovery.observe(ctx, operation, fingerprint)
}
