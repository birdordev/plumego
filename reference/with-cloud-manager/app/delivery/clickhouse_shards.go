package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var errClickHouseShards = errors.New("cannot prepare the ClickHouse shard recovery set")

type ClickHouseShardsProfile struct {
	RecoveryPoint string            `json:"recovery_point"`
	Database      string            `json:"database"`
	Table         string            `json:"table,omitempty"`
	Image         string            `json:"image"`
	WindowStart   time.Time         `json:"window_start"`
	WindowEnd     time.Time         `json:"window_end"`
	ShardCount    int               `json:"shard_count"`
	MaxBytes      int64             `json:"max_bytes"`
	Shards        []ClickHouseShard `json:"shards"`
}

type ClickHouseShard struct {
	Number         int    `json:"number"`
	Source         string `json:"source"`
	Repository     string `json:"repository"`
	BackupID       string `json:"backup_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type ClickHouseShardRestore struct {
	Number         int              `json:"number"`
	Archive        string           `json:"archive"`
	ManifestSHA256 string           `json:"manifest_sha256"`
	Manifest       SnapshotManifest `json:"manifest"`
}

type ClickHouseShardsReceipt struct {
	RecoveryPoint string                   `json:"recovery_point"`
	Destination   string                   `json:"destination"`
	Bytes         int64                    `json:"bytes"`
	WindowStart   time.Time                `json:"window_start"`
	WindowEnd     time.Time                `json:"window_end"`
	Shards        []ClickHouseShardRestore `json:"shards"`
}

func StageClickHouseShardsRestore(ctx context.Context, profile, destination string) (ClickHouseShardsReceipt, error) {
	var p ClickHouseShardsProfile
	if err := DecodeFile(profile, &p); err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	if !p.valid(destination) {
		return ClickHouseShardsReceipt{}, errClickHouseShards
	}
	parent, lock, err := lockDeliveryDirectory(ctx, filepath.Dir(destination), errClickHouseShards)
	if err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	defer func() { _ = errors.Join(lock.Close(), parent.Close()) }()
	name := filepath.Base(destination)
	if _, err := parent.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return ClickHouseShardsReceipt{}, errClickHouseShards
	}
	stage, err := os.MkdirTemp(parent.Name(), ".clickhouse-shards-")
	if err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	receipt, err := p.prepare(ctx, stage, destination)
	if err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	if err := errors.Join(ctx.Err(), syncDeliveryDirectory(stage)); err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	if _, err := parent.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return ClickHouseShardsReceipt{}, errClickHouseShards
	}
	if err := parent.Rename(filepath.Base(stage), name); err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	return receipt, syncWorkspaceFolder(parent)
}

func (p ClickHouseShardsProfile) valid(destination string) bool {
	object := ClickHouseSnapshotProfile{Database: p.Database, Table: p.Table}
	if !namePattern.MatchString(p.RecoveryPoint) || !object.validObject() || !imagePattern.MatchString(p.Image) ||
		p.MaxBytes <= 0 || p.MaxBytes > 1<<40 || p.ShardCount < 2 || p.ShardCount > 32 || len(p.Shards) != p.ShardCount ||
		p.WindowStart.IsZero() || !p.WindowEnd.After(p.WindowStart) || p.WindowEnd.Sub(p.WindowStart) > 24*time.Hour ||
		!safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) {
		return false
	}
	sources := make(map[string]struct{}, len(p.Shards))
	for i, shard := range p.Shards {
		_, repeated := sources[shard.Source]
		if repeated || shard.Number != i+1 || !namePattern.MatchString(shard.Source) || !namePattern.MatchString(shard.BackupID) ||
			!hexDigestPattern.MatchString(shard.ManifestSHA256) || privateDirectory(shard.Repository) != nil ||
			!disjointSnapshotLocations(shard.Repository, destination) {
			return false
		}
		sources[shard.Source] = struct{}{}
	}
	return true
}

func (p ClickHouseShardsProfile) prepare(ctx context.Context, stage, destination string) (ClickHouseShardsReceipt, error) {
	object := ClickHouseSnapshotProfile{Database: p.Database, Table: p.Table}
	receipt := ClickHouseShardsReceipt{RecoveryPoint: p.RecoveryPoint, Destination: destination,
		WindowStart: p.WindowStart.UTC(), WindowEnd: p.WindowEnd.UTC(), Shards: make([]ClickHouseShardRestore, 0, len(p.Shards))}
	for _, shard := range p.Shards {
		var pinned SnapshotManifest
		body, err := readPrivate(filepath.Join(shard.Repository, shard.BackupID, "manifest.json"), 64<<10)
		if err != nil || sum(body) != shard.ManifestSHA256 || decodeSiteJSON(body, &pinned) != nil ||
			pinned.Engine != "clickhouse" || pinned.Source != shard.Source || pinned.Image != p.Image || pinned.Database != object.object() ||
			pinned.CreatedAt.Before(p.WindowStart) || pinned.CreatedAt.After(p.WindowEnd) || pinned.Bytes > p.MaxBytes-receipt.Bytes {
			return ClickHouseShardsReceipt{}, fmt.Errorf("%w: shard %d manifest mismatch", errClickHouseShards, shard.Number)
		}
		folder := fmt.Sprintf("shard-%02d", shard.Number)
		meta, err := stageDatabaseArchive(ctx, shard.Repository, shard.BackupID, filepath.Join(stage, folder), "backup.zip",
			func(meta SnapshotManifest) bool { return meta == pinned })
		if err != nil {
			return ClickHouseShardsReceipt{}, fmt.Errorf("%w: shard %d archive verification failed", errClickHouseShards, shard.Number)
		}
		receipt.Bytes += meta.Bytes
		receipt.Shards = append(receipt.Shards, ClickHouseShardRestore{Number: shard.Number, Archive: folder + "/backup.zip",
			ManifestSHA256: shard.ManifestSHA256, Manifest: meta})
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return ClickHouseShardsReceipt{}, err
	}
	return receipt, writeBundleFile(filepath.Join(stage, "restore-receipt.json"), body)
}
