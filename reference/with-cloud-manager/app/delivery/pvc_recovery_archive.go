package delivery

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func verifyPVCRecoveryArchive(ctx context.Context, source io.Reader, plan PVCRecoveryPlan) error {
	_, err := readPVCRecoveryArchive(ctx, source, plan, nil)
	return err
}

func readPVCRecoveryArchive(ctx context.Context, source io.Reader, plan PVCRecoveryPlan, target *os.Root) (string, error) {
	digest, err := pvcFileSpec(plan, "").readArchive(ctx, source, plan.PayloadSHA256, plan.PayloadBytes, target)
	if err != nil {
		return "", errors.Join(errPVCFiles, err)
	}
	return digest, nil
}

func (d pvcRecovery) extractData(ctx context.Context, stage string) (_ string, retErr error) {
	meta, payload, err := openSnapshot(d.profile.Repository, d.plan.BackupID)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, payload.Close()) }()
	if meta != d.snapshot {
		return "", errPVCFiles
	}
	data := filepath.Join(stage, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(data)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return readPVCRecoveryArchive(ctx, payload, d.plan, root)
}

func (d pvcRecovery) restoredTreeDigest(ctx context.Context, dir string) (string, error) {
	return pvcFileSpec(d.plan, d.mount).readDirectory(ctx, filepath.Join(dir, "data"), d.plan.PayloadBytes)
}

func pvcFileSpec(plan PVCRecoveryPlan, mount workspaceBoundary) recoveryFileSpec {
	return recoveryFileSpec{domain: "pvc-recovery-tree-v1", sample: plan.Sample, sampleSHA: plan.SampleSHA256,
		sampleLimit: pvcRecoverySampleLimit, validPath: validPVCFilePath, mount: mount}
}
