package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// CacheAOFPreparedProfile 仅证明离线制品和私有配置一致，不代表目标预检或执行授权。
type CacheAOFPreparedProfile struct {
	RecoveryPoint string `json:"recovery_point"`
	Engine        string `json:"engine"`
	Shards        int    `json:"shards"`
	Bytes         int64  `json:"bytes"`
	ReceiptSHA256 string `json:"receipt_sha256"`
	BindingSHA256 string `json:"binding_sha256"`
}

// PrepareCacheAOFProfile 依据独立保管的回执重建本地路径，不读取备份附带的旧路径。
func PrepareCacheAOFProfile(ctx context.Context, target, repository, receiptPath, expected, destination string) (_ CacheAOFPreparedProfile, retErr error) {
	var empty CacheAOFPreparedProfile
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !hexDigestPattern.MatchString(expected) || !canonicalPrivateRecoveryDir(repository) ||
		!safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) ||
		!canonicalPrivateRecoveryDir(filepath.Dir(destination)) || !disjointSnapshotLocations(repository, destination) {
		return empty, fmt.Errorf("invalid offline receipt digest or directory layout: %w", errCacheAOFRestore)
	}
	var p CacheAOFApprovalProfile
	if err := DecodeFile(target, &p); err != nil {
		return empty, err
	}
	receipt, err := readAOFReceipt(receiptPath, expected)
	if err != nil {
		return empty, err
	}
	if err := p.bindBackup(repository, receipt); err != nil {
		return empty, err
	}
	profile, err := json.Marshal(p)
	if err != nil {
		return empty, err
	}
	if len(profile) > 64<<10 {
		return empty, fmt.Errorf("approval profile exceeds 64 KiB: %w", errCacheAOFRestore)
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".aof-profile-")
	if err != nil {
		return empty, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	file := filepath.Join(stage, "approval.json")
	if err := writeBundleFile(file, profile); err != nil {
		return empty, err
	}
	// 用连接器实际加载路径验证目标、样本键槽位和审批时限。
	loaded, err := loadCacheAOFApproval(file)
	if err != nil {
		return empty, fmt.Errorf("approval settings: %w", err)
	}
	plan, err := loaded.approval()
	if err != nil {
		return empty, fmt.Errorf("approval binding: %w", err)
	}
	verified, err := loaded.readArtifacts(ctx, "", loaded.Shards)
	if err != nil {
		return empty, fmt.Errorf("artifact verification: %w", err)
	}
	if verified.Bytes != receipt.Bytes {
		return empty, ErrCacheAOFProfileMismatch
	}
	for i, shard := range verified.Shards {
		if shard.Bytes != receipt.Shards[i].Bytes {
			return empty, ErrCacheAOFProfileMismatch
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return empty, err
	}
	return CacheAOFPreparedProfile{RecoveryPoint: plan.RecoveryPoint, Engine: plan.Engine, Shards: len(plan.Shards), Bytes: verified.Bytes,
		ReceiptSHA256: expected, BindingSHA256: plan.BindingSHA256}, nil
}

func (p *CacheAOFApprovalProfile) bindBackup(repository string, r CacheAOFReceipt) error {
	if p.Shards != nil || len(r.Shards) < 1 || len(r.Shards) > 32 || r.Bytes <= 0 || r.Bytes > p.MaxBytes ||
		p.Engine != "" && p.Engine != r.Engine || p.Image != "" && p.Image != r.Image || p.RecoveryPoint != "" && p.RecoveryPoint != r.RecoveryPoint {
		return ErrCacheAOFProfileMismatch
	}
	p.Engine, p.Image, p.RecoveryPoint = r.Engine, r.Image, r.RecoveryPoint
	for _, s := range r.Shards {
		if !namePattern.MatchString(s.Name) || len(s.Name) > 32 {
			return fmt.Errorf("invalid receipt shard name: %w", errCacheAOFRestore)
		}
		dir := filepath.Join(repository, s.Name, "appendonlydir")
		if !canonicalPrivateRecoveryDir(dir) {
			return fmt.Errorf("invalid relocated directory for %s: %w", s.Name, errCacheAOFRestore)
		}
		p.Shards = append(p.Shards, CacheAOFShard{Name: s.Name, Directory: dir, ManifestSHA256: s.ManifestSHA256, Files: s.Files, Slots: s.Slots})
	}
	return nil
}

func readAOFReceipt(receiptPath, expected string) (CacheAOFReceipt, error) {
	raw, err := readPrivate(receiptPath, 128<<10)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	if sum(raw) != expected {
		return CacheAOFReceipt{}, ErrCacheAOFProfileMismatch
	}
	var receipt CacheAOFReceipt
	if err := decodeSiteJSON(raw, &receipt); err != nil {
		return CacheAOFReceipt{}, err
	}
	return receipt, nil
}
