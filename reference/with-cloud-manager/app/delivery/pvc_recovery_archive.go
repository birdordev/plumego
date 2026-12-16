package delivery

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path"
)

func verifyPVCRecoveryArchive(ctx context.Context, source io.Reader, plan PVCRecoveryPlan) error {
	hash := sha256.New()
	readback := &snapshotWriter{ctx: ctx, dst: hash, limit: plan.PayloadBytes}
	stream := io.TeeReader(io.LimitReader(source, plan.PayloadBytes+1), readback)
	directories := make(map[string]bool)
	sampleVerified := false
	err := walkSnapshotArchive(ctx, stream, validPVCFilePath, func(header *tar.Header, entry io.Reader) error {
		if _, exists := directories[header.Name]; exists {
			return errPVCFiles
		}
		if parent := path.Dir(header.Name); parent != "." && !directories[parent] {
			return errPVCFiles
		}
		switch header.Typeflag {
		case tar.TypeDir:
			directories[header.Name] = true
		case tar.TypeReg:
			directories[header.Name] = false
			if header.Name != plan.Sample {
				return nil
			}
			if header.Size < 0 || header.Size > pvcRecoverySampleLimit {
				return errPVCFiles
			}
			sample := sha256.New()
			if _, err := io.CopyN(sample, entry, header.Size); err != nil {
				return err
			}
			sampleVerified = hex.EncodeToString(sample.Sum(nil)) == plan.SampleSHA256
		default:
			return errPVCFiles
		}
		return nil
	})
	if err != nil {
		return errors.Join(errPVCFiles, err)
	}
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return errors.Join(errPVCFiles, err)
	}
	if !sampleVerified || readback.written != plan.PayloadBytes || hex.EncodeToString(hash.Sum(nil)) != plan.PayloadSHA256 {
		return errPVCFiles
	}
	return ctx.Err()
}
