package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func stageDatabaseArchive(ctx context.Context, repository, id, destination, filename string, matches func(SnapshotManifest) bool) (_ SnapshotManifest, retErr error) {
	parent := filepath.Dir(destination)
	if !safeAbsolute(destination) || privateDirectory(parent) != nil ||
		!namePattern.MatchString(filepath.Base(destination)) || !disjointSnapshotLocations(destination, repository) {
		return SnapshotManifest{}, errors.New("restore requires a new protected database archive directory")
	}
	meta, src, err := openSnapshot(repository, id)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	if !matches(meta) {
		return SnapshotManifest{}, errors.New("database snapshot does not match recovery profile")
	}
	stage, err := os.MkdirTemp(parent, ".database-restore-")
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	file, err := os.OpenFile(filepath.Join(stage, filename), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return SnapshotManifest{}, err
	}
	hash := sha256.New()
	checked := &snapshotWriter{ctx: ctx, dst: io.MultiWriter(file, hash)}
	n, copyErr := io.Copy(checked, io.LimitReader(src, meta.Bytes+1))
	if err := errors.Join(copyErr, file.Sync(), file.Close()); err != nil {
		return SnapshotManifest{}, err
	}
	if n != meta.Bytes || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return SnapshotManifest{}, errors.New("database snapshot checksum mismatch")
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return SnapshotManifest{}, err
	}
	return meta, nil
}
