package delivery

import (
	"context"
	"errors"
	"os"
)

func (d siteRecoveryDrill) fileSpec() recoveryFileSpec {
	return recoveryFileSpec{domain: "site-recovery-website-v1", sample: d.profile.FileSample,
		sampleSHA: d.profile.FileSHA256, sampleLimit: recoverySampleLimit, validPath: validSitePath}
}

func (d siteRecoveryDrill) stageWebsite(ctx context.Context, website string) (_ string, retErr error) {
	expected := d.point.Files.Manifest
	meta, payload, err := openSnapshot(d.profile.Repository, expected.ID)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, payload.Close()) }()
	if meta != expected {
		return "", errRecoveryDrill
	}
	if err := os.Mkdir(website, 0700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(website)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return d.fileSpec().readArchive(ctx, payload, meta.SHA256, meta.Bytes, root)
}

func (d siteRecoveryDrill) verifyWebsite(ctx context.Context, website, expected string) error {
	digest, err := d.fileSpec().readDirectory(ctx, website, d.point.Files.Manifest.Bytes)
	if err != nil || digest != expected {
		return errors.Join(errRecoveryDrill, err)
	}
	return nil
}
