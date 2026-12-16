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

func (s recoveryFileSpec) readArchive(ctx context.Context, source io.Reader, payloadSHA string, payloadBytes int64, target *os.Root) (string, error) {
	hash := sha256.New()
	readback := &snapshotWriter{ctx: ctx, dst: hash, limit: payloadBytes}
	stream := io.TeeReader(io.LimitReader(source, payloadBytes+1), readback)
	tree := make(recoveryFileTree)
	sampleVerified := false
	err := walkSnapshotArchive(ctx, stream, s.validPath, func(header *tar.Header, entry io.Reader) error {
		if _, exists := tree[header.Name]; exists {
			return errRecoveryFileTree
		}
		if parent := path.Dir(header.Name); parent != "." && !tree[parent].directory {
			return errRecoveryFileTree
		}
		name := filepath.FromSlash(header.Name)
		switch header.Typeflag {
		case tar.TypeDir:
			tree[header.Name] = recoveryFileEntry{directory: true}
			if target != nil {
				return target.Mkdir(name, 0700)
			}
		case tar.TypeReg:
			isSample := header.Name == s.sample
			if header.Size < 0 || isSample && header.Size > s.sampleLimit {
				return errRecoveryFileTree
			}
			item := recoveryFileEntry{size: header.Size}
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
				sampleVerified = item.digest == s.sampleSHA
			}
			tree[header.Name] = item
		default:
			return errRecoveryFileTree
		}
		return nil
	})
	if err != nil {
		return "", errors.Join(errRecoveryFileTree, err)
	}
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return "", err
	}
	if !sampleVerified || readback.written != payloadBytes || hex.EncodeToString(hash.Sum(nil)) != payloadSHA {
		return "", errRecoveryFileTree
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
	return tree.digest(s.domain)
}
