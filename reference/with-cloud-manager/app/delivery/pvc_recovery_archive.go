package delivery

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
)

func verifyPVCRecoveryArchive(ctx context.Context, source io.Reader, plan PVCRecoveryPlan) error {
	_, err := readPVCRecoveryArchive(ctx, source, plan, nil)
	return err
}

func readPVCRecoveryArchive(ctx context.Context, source io.Reader, plan PVCRecoveryPlan, target *os.Root) (string, error) {
	hash := sha256.New()
	readback := &snapshotWriter{ctx: ctx, dst: hash, limit: plan.PayloadBytes}
	stream := io.TeeReader(io.LimitReader(source, plan.PayloadBytes+1), readback)
	tree := make(pvcRecoveryTree)
	sampleVerified := false
	err := walkSnapshotArchive(ctx, stream, validPVCFilePath, func(header *tar.Header, entry io.Reader) error {
		if _, exists := tree[header.Name]; exists {
			return errPVCFiles
		}
		if parent := path.Dir(header.Name); parent != "." && !tree[parent].directory {
			return errPVCFiles
		}
		name := filepath.FromSlash(header.Name)
		switch header.Typeflag {
		case tar.TypeDir:
			tree[header.Name] = pvcRecoveryEntry{directory: true}
			if target != nil {
				return target.Mkdir(name, 0700)
			}
		case tar.TypeReg:
			isSample := header.Name == plan.Sample
			if header.Size < 0 || isSample && header.Size > pvcRecoverySampleLimit {
				return errPVCFiles
			}
			item := pvcRecoveryEntry{size: header.Size}
			if target != nil || isSample {
				digest := sha256.New()
				if target != nil {
					if err := restoreWebsiteFile(target, name, header, io.TeeReader(entry, digest)); err != nil {
						return err
					}
				} else if _, err := io.CopyN(digest, entry, header.Size); err != nil {
					return err
				}
				item.digest = hex.EncodeToString(digest.Sum(nil))
			}
			if isSample {
				sampleVerified = item.digest == plan.SampleSHA256
			}
			tree[header.Name] = item
		default:
			return errPVCFiles
		}
		return nil
	})
	if err != nil {
		return "", errors.Join(errPVCFiles, err)
	}
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return "", err
	}
	if !sampleVerified || readback.written != plan.PayloadBytes || hex.EncodeToString(hash.Sum(nil)) != plan.PayloadSHA256 {
		return "", errPVCFiles
	}
	if target == nil {
		return "", ctx.Err()
	}
	for _, name := range slices.Sorted(maps.Keys(tree)) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if tree[name].directory {
			dir, err := openWorkspaceReadOnly(target, filepath.FromSlash(name))
			if err != nil {
				return "", err
			}
			if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
				return "", err
			}
		}
	}
	if err := syncWorkspaceFolder(target); err != nil {
		return "", err
	}
	return tree.digest()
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
