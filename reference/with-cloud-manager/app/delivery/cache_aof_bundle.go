package delivery

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const cacheAOFBundleEngine = "cache-aof"
const cacheAOFProofEntry = "receipt.sha256"

// CacheAOFBundle 使用独立回执固定制品集合，跨站传输时不携带源路径或审批资料。
type CacheAOFBundle struct {
	Repository    string
	BackupID      string
	Name          string
	Receipt       string
	ReceiptSHA256 string
}

func (b CacheAOFBundle) proof() (CacheAOFReceipt, error) {
	if !namePattern.MatchString(b.BackupID) || !namePattern.MatchString(b.Name) || !canonicalPrivateRecoveryDir(b.Repository) || !hexDigestPattern.MatchString(b.ReceiptSHA256) {
		return CacheAOFReceipt{}, errCacheAOFRestore
	}
	r, err := readAOFReceipt(b.Receipt, b.ReceiptSHA256)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	if (r.Engine != "redis" && r.Engine != "valkey") || !imagePattern.MatchString(r.Image) || !namePattern.MatchString(r.RecoveryPoint) || len(r.Shards) < 1 || len(r.Shards) > 32 || r.Bytes <= 0 || r.Bytes > maxSnapshotBytes {
		return CacheAOFReceipt{}, errCacheAOFRestore
	}
	seen := map[string]bool{}
	shards := make([]CacheAOFShard, 0, len(r.Shards))
	var total int64
	for _, s := range r.Shards {
		if seen[s.Name] || !namePattern.MatchString(s.Name) || len(s.Name) > 32 || !hexDigestPattern.MatchString(s.ManifestSHA256) || s.Bytes <= 0 || s.Bytes > r.Bytes-total {
			return CacheAOFReceipt{}, errCacheAOFRestore
		}
		seen[s.Name] = true
		total += s.Bytes
		shards = append(shards, CacheAOFShard{Slots: s.Slots})
	}
	if total != r.Bytes || !cacheAOFCoversSlots(shards) {
		return CacheAOFReceipt{}, errCacheAOFRestore
	}
	return r, nil
}

// Export 仅按清单顺序读取已固定的活动片段，快照成功发布前逐个核对内容。
func (b CacheAOFBundle) Export(ctx context.Context, root string) (SnapshotManifest, error) {
	r, err := b.proof()
	if err != nil {
		return SnapshotManifest{}, err
	}
	if !canonicalPrivateRecoveryDir(root) || !disjointSnapshotLocations(root, b.Repository) {
		return SnapshotManifest{}, errCacheAOFRestore
	}
	meta := SnapshotManifest{ID: b.BackupID, Engine: cacheAOFBundleEngine, EngineID: r.Engine, Source: b.Name, Image: r.Image}
	return writeSnapshot(ctx, b.Repository, meta, func(out io.Writer) (retErr error) {
		archive := tar.NewWriter(out)
		defer func() { retErr = errors.Join(retErr, archive.Close()) }()
		if err := writeRecoveryBundleBytes(archive, cacheAOFProofEntry, []byte(b.ReceiptSHA256)); err != nil {
			return err
		}
		for _, s := range r.Shards {
			if err := s.export(ctx, root, archive); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
}

func (s cacheAOFShardResult) export(ctx context.Context, root string, archive *tar.Writer) (retErr error) {
	dir := filepath.Join(root, s.Name, "appendonlydir")
	if !canonicalPrivateRecoveryDir(dir) {
		return errCacheAOFRestore
	}
	src, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	raw, err := readSiteDestination(src, cacheAOFManifest)
	if err != nil {
		return err
	}
	files, err := s.chain(raw)
	if err != nil {
		return err
	}
	if err := writeRecoveryBundleBytes(archive, s.Name+"/"+cacheAOFManifest, raw); err != nil {
		return err
	}
	remaining := s.Bytes - int64(len(raw))
	for _, name := range files {
		n, err := readCacheAOFPart(ctx, src, "", name, s.Files[name], remaining, func(size int64) (io.Writer, error) {
			header := &tar.Header{Name: s.Name + "/" + name, Size: size, Mode: 0600, Format: tar.FormatGNU}
			return archive, archive.WriteHeader(header)
		})
		if err != nil {
			return err
		}
		remaining -= n
	}
	if remaining != 0 {
		return ErrCacheAOFProfileMismatch
	}
	return nil
}

func (s cacheAOFShardResult) chain(raw []byte) ([]string, error) {
	if sum(raw) != s.ManifestSHA256 || int64(len(raw)) > s.Bytes {
		return nil, ErrCacheAOFProfileMismatch
	}
	return cacheAOFChain(raw, s.Files)
}
