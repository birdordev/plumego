package delivery

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Import 只发布到空闲新路径，解包路径由可信分片清单生成。
func (b CacheAOFBundle) Import(ctx context.Context, manifestSHA, destination string) (_ CacheAOFReceipt, retErr error) {
	var empty CacheAOFReceipt
	r, err := b.proof()
	if err != nil {
		return empty, err
	}
	parent := filepath.Dir(destination)
	if !hexDigestPattern.MatchString(manifestSHA) || !safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) || !canonicalPrivateRecoveryDir(parent) || !disjointSnapshotLocations(destination, b.Repository) {
		return empty, errCacheAOFRestore
	}
	repo, err := openSnapshotRepository(ctx, b.Repository)
	if err != nil {
		return empty, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	body, err := readPrivate(filepath.Join(repo.path, b.BackupID, "manifest.json"), 64<<10)
	if err != nil {
		return empty, err
	}
	if sum(body) != manifestSHA {
		return empty, ErrCacheAOFProfileMismatch
	}
	var approved SnapshotManifest
	if err := decodeSiteJSON(body, &approved); err != nil {
		return empty, err
	}
	meta, file, err := openSnapshot(repo.path, b.BackupID)
	if err != nil {
		return empty, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if meta != approved || meta.Engine != cacheAOFBundleEngine || meta.Source != b.Name || meta.EngineID != r.Engine || meta.Image != r.Image || meta.Bytes <= r.Bytes {
		return empty, ErrCacheAOFProfileMismatch
	}
	stage, err := os.MkdirTemp(parent, ".cache-import-")
	if err != nil {
		return empty, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	hash := sha256.New()
	counter := &snapshotWriter{ctx: ctx, dst: hash}
	stream := io.TeeReader(io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, meta.Bytes+1), counter)
	archive := tar.NewReader(stream)
	proof, err := readRecoveryBundleBytes(archive, cacheAOFProofEntry)
	if err != nil || string(proof) != b.ReceiptSHA256 {
		return empty, errors.Join(ErrCacheAOFProfileMismatch, err)
	}
	for _, s := range r.Shards {
		if err := s.extract(ctx, stage, archive); err != nil {
			return empty, err
		}
	}
	if _, err := archive.Next(); err != io.EOF {
		return empty, errors.Join(errCacheAOFRestore, err)
	}
	var tail [1]byte
	if _, err := stream.Read(tail[:]); err != io.EOF || counter.written != meta.Bytes || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return empty, errors.Join(ErrCacheAOFProfileMismatch, err)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return empty, err
	}
	return r, nil
}

func (s cacheAOFShardResult) extract(ctx context.Context, stage string, archive *tar.Reader) error {
	raw, err := readRecoveryBundleBytes(archive, s.Name+"/"+cacheAOFManifest)
	if err != nil {
		return err
	}
	files, err := s.chain(raw)
	if err != nil {
		return err
	}
	dir := filepath.Join(stage, s.Name, "appendonlydir")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	remaining := s.Bytes - int64(len(raw))
	for _, name := range files {
		h, err := archive.Next()
		if err != nil || !validRecoveryBundleEntry(h, s.Name+"/"+name) || h.Size < 0 || h.Size > remaining {
			return errors.Join(errCacheAOFRestore, err)
		}
		out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		copyErr := copyRecoveryBundlePayload(ctx, out, archive, SnapshotManifest{Bytes: h.Size, SHA256: s.Files[name]})
		if err := errors.Join(copyErr, out.Sync(), out.Close()); err != nil {
			return err
		}
		remaining -= h.Size
	}
	if remaining != 0 {
		return ErrCacheAOFProfileMismatch
	}
	if err := writeBundleFile(filepath.Join(dir, cacheAOFManifest), raw); err != nil {
		return err
	}
	return errors.Join(syncDeliveryDirectory(dir), syncDeliveryDirectory(filepath.Dir(dir)))
}
