package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

var errCacheAOFBackup = errors.New("invalid or changing offline AOF backup source")

// BackupCacheAOF 从停写的多段 AOF 目录生成独立恢复集，调用方负责冻结所有分片。
func BackupCacheAOF(ctx context.Context, profilePath, destination string) (_ CacheAOFReceipt, retErr error) {
	var input struct {
		CacheAOFRestoreProfile
		Views map[string]string `json:"cluster_views"`
	}
	if err := DecodeFile(profilePath, &input); err != nil {
		return CacheAOFReceipt{}, err
	}
	p := input.CacheAOFRestoreProfile
	views, err := captureAOFTopology(ctx, p.Shards, input.Views)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	if !p.validLayout(destination) {
		return CacheAOFReceipt{}, errCacheAOFBackup
	}
	if err := ctx.Err(); err != nil {
		return CacheAOFReceipt{}, err
	}
	snapshots := make([]aofSourceSnapshot, len(p.Shards))
	remaining := p.MaxBytes
	for i := range p.Shards {
		shard := &p.Shards[i]
		if shard.ManifestSHA256 != "" || shard.Files != nil {
			return CacheAOFReceipt{}, errCacheAOFBackup
		}
		snapshot, size, err := pinCacheAOFSource(ctx, shard, remaining)
		if err != nil {
			return CacheAOFReceipt{}, err
		}
		for _, prior := range snapshots[:i] {
			if os.SameFile(prior.directory, snapshot.directory) {
				return CacheAOFReceipt{}, errCacheAOFBackup
			}
		}
		snapshots[i] = snapshot
		remaining -= size
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".aof-backup-")
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	// 再次从源读取并使用恢复路径逐个验证摘要，不能只相信首次扫描。
	receipt, err := p.readArtifacts(ctx, stage, p.Shards)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	for i, shard := range p.Shards {
		if err := snapshots[i].verify(shard.Directory); err != nil {
			return CacheAOFReceipt{}, err
		}
		target := filepath.Join(destination, shard.Name, "appendonlydir")
		if !safeAbsolute(target) {
			return CacheAOFReceipt{}, errCacheAOFBackup
		}
		p.Shards[i].Directory = target
	}
	profile, err := json.Marshal(p)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	// 与 DecodeFile 的私有配置读取上限保持一致。
	if len(profile) > 64<<10 || !safeAbsolute(filepath.Join(destination, "restore.json")) {
		return CacheAOFReceipt{}, errCacheAOFBackup
	}
	if err := writeBundleFile(filepath.Join(stage, "restore.json"), profile); err != nil {
		return CacheAOFReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return CacheAOFReceipt{}, err
	}
	for path, digest := range views {
		body, err := readPrivate(path, maxAOFClusterView)
		if err != nil {
			return CacheAOFReceipt{}, err
		}
		if sum(body) != digest {
			return CacheAOFReceipt{}, errAOFTopology
		}
	}
	if err := ctx.Err(); err != nil {
		return CacheAOFReceipt{}, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return CacheAOFReceipt{}, err
	}
	return receipt, nil
}

type aofSourceSnapshot struct {
	directory os.FileInfo
	files     map[string]os.FileInfo
}

func (s aofSourceSnapshot) verify(path string) error {
	if err := unchangedAOFSource(path, s.directory); err != nil {
		return err
	}
	for name, info := range s.files {
		if err := unchangedAOFSource(filepath.Join(path, name), info); err != nil {
			return err
		}
	}
	return nil
}

func unchangedAOFSource(path string, prior os.FileInfo) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(prior, info) || prior.Mode() != info.Mode() || prior.Size() != info.Size() || !prior.ModTime().Equal(info.ModTime()) {
		return errCacheAOFBackup
	}
	return nil
}

func pinCacheAOFSource(ctx context.Context, shard *CacheAOFShard, budget int64) (snapshot aofSourceSnapshot, total int64, retErr error) {
	if err := ctx.Err(); err != nil {
		return snapshot, 0, err
	}
	if err := privateDirectory(shard.Directory); err != nil {
		return snapshot, 0, err
	}
	root, err := os.OpenRoot(shard.Directory)
	if err != nil {
		return snapshot, 0, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	snapshot.directory, err = root.Stat(".")
	if err != nil {
		return snapshot, 0, err
	}
	manifestInfo, err := root.Lstat(cacheAOFManifest)
	if err != nil {
		return snapshot, 0, err
	}
	if manifestInfo.Size() > budget || manifestInfo.Size() > 32<<10 {
		return snapshot, 0, errCacheAOFBackup
	}
	raw, err := readSiteDestination(root, cacheAOFManifest)
	if err != nil {
		return snapshot, 0, err
	}
	names, err := cacheAOFManifestNames(raw)
	if err != nil {
		return snapshot, 0, err
	}
	total = int64(len(raw))
	shard.ManifestSHA256 = sum(raw)
	shard.Files = make(map[string]string, len(names))
	snapshot.files = map[string]os.FileInfo{cacheAOFManifest: manifestInfo}
	for _, name := range names {
		info, err := root.Lstat(name)
		if err != nil {
			return snapshot, 0, err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > budget-total {
			return snapshot, 0, errCacheAOFBackup
		}
		digest, err := hashCacheAOFPart(ctx, root, name, info)
		if err != nil {
			return snapshot, 0, err
		}
		snapshot.files[name] = info
		shard.Files[name] = digest
		total += info.Size()
	}
	return snapshot, total, nil
}

func hashCacheAOFPart(ctx context.Context, root *os.Root, name string, info os.FileInfo) (_ string, retErr error) {
	f, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	current, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, current) || current.Mode() != info.Mode() {
		return "", errCacheAOFBackup
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(workspaceCopyReader{ctx: ctx, source: f}, info.Size()+1))
	if err != nil {
		return "", err
	}
	if n != info.Size() {
		return "", errCacheAOFBackup
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
