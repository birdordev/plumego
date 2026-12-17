package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const cacheAOFManifest = "appendonly.aof.manifest"

var errCacheAOFRestore = errors.New("cannot stage the cache AOF recovery set")

type CacheAOFRestoreProfile struct {
	RecoveryPoint string          `json:"recovery_point"`
	Engine        string          `json:"engine"`
	Image         string          `json:"image"`
	MaxBytes      int64           `json:"max_bytes"`
	Shards        []CacheAOFShard `json:"shards"`
}

type CacheAOFShard struct {
	Name           string            `json:"name"`
	Directory      string            `json:"directory"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	Files          map[string]string `json:"files"`
	Slots          []CacheSlotRange  `json:"slots,omitempty"`
}

type CacheSlotRange struct {
	First int `json:"first"`
	Last  int `json:"last"`
}

type CacheAOFReceipt struct {
	RecoveryPoint string                `json:"recovery_point"`
	Engine        string                `json:"engine"`
	Image         string                `json:"image"`
	Shards        []cacheAOFShardResult `json:"shards"`
	Bytes         int64                 `json:"bytes"`
}

type cacheAOFShardResult struct {
	Name           string            `json:"name"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	Files          map[string]string `json:"files"`
	Slots          []CacheSlotRange  `json:"slots,omitempty"`
	Bytes          int64             `json:"bytes"`
}

func StageCacheAOFRestore(ctx context.Context, profilePath, destination string) (CacheAOFReceipt, error) {
	var p CacheAOFRestoreProfile
	if err := DecodeFile(profilePath, &p); err != nil {
		return CacheAOFReceipt{}, err
	}
	return p.stage(ctx, destination)
}

func (p CacheAOFRestoreProfile) stage(ctx context.Context, destination string) (_ CacheAOFReceipt, retErr error) {
	if !p.valid(destination) {
		return CacheAOFReceipt{}, errCacheAOFRestore
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".cache-aof-")
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	receipt, err := p.readArtifacts(ctx, stage, p.Shards)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return CacheAOFReceipt{}, err
	}
	if err := writeBundleFile(filepath.Join(stage, "restore-receipt.json"), body); err != nil {
		return CacheAOFReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return CacheAOFReceipt{}, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return CacheAOFReceipt{}, err
	}
	return receipt, nil
}

func (p CacheAOFRestoreProfile) readArtifacts(ctx context.Context, stage string, shards []CacheAOFShard) (CacheAOFReceipt, error) {
	receipt := CacheAOFReceipt{RecoveryPoint: p.RecoveryPoint, Engine: p.Engine, Image: p.Image}
	for _, shard := range shards {
		if err := ctx.Err(); err != nil {
			return CacheAOFReceipt{}, err
		}
		size, err := shard.readArtifacts(ctx, stage, p.MaxBytes-receipt.Bytes)
		if err != nil {
			return CacheAOFReceipt{}, fmt.Errorf("cache AOF shard %s: %w", shard.Name, errors.Join(errCacheAOFRestore, err))
		}
		receipt.Shards = append(receipt.Shards, cacheAOFShardResult{Name: shard.Name, ManifestSHA256: shard.ManifestSHA256,
			Files: shard.Files, Slots: shard.Slots, Bytes: size})
		receipt.Bytes += size
	}
	return receipt, ctx.Err()
}

func (p CacheAOFRestoreProfile) valid(destination string) bool {
	for _, shard := range p.Shards {
		if !hexDigestPattern.MatchString(shard.ManifestSHA256) || len(shard.Files) == 0 || len(shard.Files) > 128 {
			return false
		}
	}
	return p.validLayout(destination)
}

func (p CacheAOFRestoreProfile) validLayout(destination string) bool {
	if (p.Engine != "redis" && p.Engine != "valkey") || !imagePattern.MatchString(p.Image) ||
		!namePattern.MatchString(p.RecoveryPoint) || p.MaxBytes <= 0 || p.MaxBytes > 1<<40 || len(p.Shards) == 0 || len(p.Shards) > 32 ||
		!safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) || privateDirectory(filepath.Dir(destination)) != nil {
		return false
	}
	names, paths := make(map[string]bool), make(map[string]bool)
	for _, shard := range p.Shards {
		if names[shard.Name] || paths[shard.Directory] || !namePattern.MatchString(shard.Name) ||
			!safeAbsolute(shard.Directory) ||
			!disjointSnapshotLocations(shard.Directory, destination) {
			return false
		}
		names[shard.Name], paths[shard.Directory] = true, true
	}
	return cacheAOFCoversSlots(p.Shards)
}

func cacheAOFCoversSlots(shards []CacheAOFShard) bool {
	if len(shards) == 1 && len(shards[0].Slots) == 0 {
		return true
	}
	var used [16384]bool
	left := len(used)
	for _, shard := range shards {
		if len(shard.Slots) == 0 || len(shard.Slots) > 128 {
			return false
		}
		for _, span := range shard.Slots {
			if span.First < 0 || span.Last < span.First || span.Last >= len(used) {
				return false
			}
			for slot := span.First; slot <= span.Last; slot++ {
				if used[slot] {
					return false
				}
				used[slot] = true
				left--
			}
		}
	}
	return left == 0
}

func (shard CacheAOFShard) readArtifacts(ctx context.Context, stage string, budget int64) (_ int64, retErr error) {
	if err := privateDirectory(shard.Directory); err != nil {
		return 0, err
	}
	source, err := os.OpenRoot(shard.Directory)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	manifest, err := readSiteDestination(source, cacheAOFManifest)
	if err != nil {
		return 0, err
	}
	if sum(manifest) != shard.ManifestSHA256 || int64(len(manifest)) > budget {
		return 0, errCacheAOFRestore
	}
	files, err := cacheAOFChain(manifest, shard.Files)
	if err != nil {
		return 0, err
	}
	var target string
	if stage != "" {
		target = filepath.Join(stage, shard.Name, "appendonlydir")
		if err := os.MkdirAll(target, 0700); err != nil {
			return 0, err
		}
	}
	total := int64(len(manifest))
	for _, name := range files {
		size, err := readCacheAOFPart(ctx, source, target, name, shard.Files[name], budget-total, nil)
		if err != nil {
			return 0, err
		}
		total += size
	}
	if target == "" {
		return total, nil
	}
	if err := writeBundleFile(filepath.Join(target, cacheAOFManifest), manifest); err != nil {
		return 0, err
	}
	return total, errors.Join(syncDeliveryDirectory(target), syncDeliveryDirectory(filepath.Dir(target)))
}

func cacheAOFChain(raw []byte, pins map[string]string) ([]string, error) {
	files, err := cacheAOFManifestNames(raw)
	if err != nil || len(files) != len(pins) {
		return nil, errCacheAOFRestore
	}
	for _, name := range files {
		if !hexDigestPattern.MatchString(pins[name]) {
			return nil, errCacheAOFRestore
		}
	}
	return files, nil
}

func cacheAOFManifestNames(raw []byte) ([]string, error) {
	var files []string
	seen := make(map[string]bool)
	lastIncrement := uint64(0)
	if len(raw) > 32<<10 || len(raw) == 0 {
		return nil, errCacheAOFRestore
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 6 || fields[0] != "file" || fields[2] != "seq" || fields[4] != "type" {
			return nil, errCacheAOFRestore
		}
		name, sequence, kind := fields[1], fields[3], fields[5]
		seq, err := strconv.ParseUint(sequence, 10, 63)
		if err != nil || seq == 0 || strconv.FormatUint(seq, 10) != sequence || seen[name] || len(files) >= 128 {
			return nil, errCacheAOFRestore
		}
		stem := "appendonly.aof." + sequence
		switch kind {
		case "b":
			if len(files) != 0 || (name != stem+".base.rdb" && name != stem+".base.aof") {
				return nil, errCacheAOFRestore
			}
		case "i":
			if seq <= lastIncrement || name != stem+".incr.aof" {
				return nil, errCacheAOFRestore
			}
			lastIncrement = seq
		default:
			return nil, errCacheAOFRestore
		}
		files = append(files, name)
		seen[name] = true
	}
	return files, nil
}

func readCacheAOFPart(ctx context.Context, source *os.Root, target, name, digest string, budget int64, stream func(int64) (io.Writer, error)) (_ int64, retErr error) {
	info, err := source.Lstat(name)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > budget {
		return 0, errCacheAOFRestore
	}
	in, err := openWorkspaceReadOnly(source, name)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, in.Close()) }()
	actual, err := in.Stat()
	if err != nil {
		return 0, err
	}
	if !os.SameFile(info, actual) || actual.Size() != info.Size() {
		return 0, errCacheAOFRestore
	}
	if stream != nil {
		writer, err := stream(info.Size())
		if err != nil {
			return 0, err
		}
		return info.Size(), streamWorkspaceCopy(ctx, writer, in, info, digest)
	}
	if target == "" {
		return info.Size(), streamWorkspaceCopy(ctx, io.Discard, in, info, digest)
	}
	out, err := os.OpenFile(filepath.Join(target, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	if err := streamWorkspaceCopy(ctx, out, in, info, digest); err != nil {
		return 0, errors.Join(err, out.Close())
	}
	return info.Size(), errors.Join(out.Sync(), out.Close())
}
