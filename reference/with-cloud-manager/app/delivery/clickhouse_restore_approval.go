package delivery

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var errClickHouseRestore = errors.New("cannot verify the approved ClickHouse restore")

type ClickHouseRestoreProfile struct {
	Name            string                   `json:"name"`
	RecoveryPoint   string                   `json:"recovery_point"`
	Database        string                   `json:"database"`
	Table           string                   `json:"table,omitempty"`
	TargetDatabase  string                   `json:"target_database"`
	TargetTable     string                   `json:"target_table,omitempty"`
	ReportDirectory string                   `json:"report_directory"`
	WindowStart     time.Time                `json:"window_start"`
	WindowEnd       time.Time                `json:"window_end"`
	FailureAt       time.Time                `json:"failure_at"`
	MaxRPOMS        *int64                   `json:"max_rpo_ms"`
	MaxRTOMS        int64                    `json:"max_rto_ms"`
	MaxBytes        int64                    `json:"max_bytes"`
	Shards          []ClickHouseRestoreShard `json:"shards"`
	ConsoleRecovery bool                     `json:"console_recovery,omitempty"`
}

type ClickHouseRestoreShard struct {
	ClickHouseShard
	Target       snapshotContainer      `json:"target"`
	Mode         string                 `json:"mode"`
	BackupPath   string                 `json:"backup_path"`
	ClientConfig string                 `json:"client_config,omitempty"`
	Witnesses    []ClickHouseRestoreRow `json:"witnesses"`
}

type ClickHouseRestoreRow struct {
	Table      string `json:"table"`
	Rows       string `json:"rows"`
	Checksum   string `json:"checksum"`
	Partitions string `json:"partitions"`
}

type ClickHouseRestoreSummary struct {
	Mode     string `json:"mode"`
	Target   string `json:"target"`
	Artifact string `json:"artifact"`
}

type ClickHouseRestoreApproval struct {
	Name              string                     `json:"name"`
	RecoveryPoint     string                     `json:"recovery_point"`
	Source            string                     `json:"source"`
	Destination       string                     `json:"destination"`
	BindingSHA256     string                     `json:"binding_sha256"`
	ManifestSHA256    string                     `json:"manifest_sha256"`
	WindowStart       time.Time                  `json:"window_start"`
	WindowEnd         time.Time                  `json:"window_end"`
	FailureAt         time.Time                  `json:"failure_at"`
	MaxRPOMS          int64                      `json:"max_rpo_ms"`
	MaxRTOMS          int64                      `json:"max_rto_ms"`
	Shards            []ClickHouseRestoreSummary `json:"shards"`
	CatalogGeneration string                     `json:"catalog_generation,omitempty"`
}

func (p ClickHouseRestoreApproval) Valid() bool {
	if !namePattern.MatchString(p.Name) || !namePattern.MatchString(p.RecoveryPoint) ||
		!validClickHouseRestoreName(p.Source) || !validClickHouseRestoreName(p.Destination) ||
		!hexDigestPattern.MatchString(p.BindingSHA256) || !hexDigestPattern.MatchString(p.ManifestSHA256) ||
		p.WindowStart.IsZero() || !p.WindowEnd.After(p.WindowStart) || p.FailureAt.Before(p.WindowEnd) ||
		p.WindowStart.Location() != time.UTC || p.WindowEnd.Location() != time.UTC || p.FailureAt.Location() != time.UTC ||
		p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 || len(p.Shards) == 0 || len(p.Shards) > 32 ||
		p.CatalogGeneration != "" && !hexDigestPattern.MatchString(p.CatalogGeneration) {
		return false
	}
	for _, shard := range p.Shards {
		if (shard.Mode != "full" && shard.Mode != "incremental") || !shortDigest(shard.Target) || !shortDigest(shard.Artifact) {
			return false
		}
	}
	return true
}

func shortDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 6 && hex.EncodeToString(decoded) == value
}

func validClickHouseRestoreName(value string) bool {
	db, table, named := strings.Cut(value, ".")
	return (!named || table != "") && (ClickHouseSnapshotProfile{Database: db, Table: table}).validObject()
}

func loadClickHouseRestore(file string) (ClickHouseRestoreProfile, error) {
	var p ClickHouseRestoreProfile
	if err := DecodeFile(file, &p); err != nil {
		return p, err
	}
	src, dst := p.sourceObject(), p.destinationObject()
	if !namePattern.MatchString(p.Name) || !namePattern.MatchString(p.RecoveryPoint) || !src.validObject() || !dst.validObject() ||
		(p.Table == "") != (p.TargetTable == "") || !canonicalPrivateRecoveryDir(p.ReportDirectory) || p.WindowStart.IsZero() ||
		!p.WindowEnd.After(p.WindowStart) || p.WindowEnd.Sub(p.WindowStart) > 24*time.Hour || p.FailureAt.Before(p.WindowEnd) ||
		p.FailureAt.After(time.Now()) || p.MaxRPOMS == nil || *p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 ||
		p.MaxBytes <= 0 || p.MaxBytes > 1<<40 || len(p.Shards) == 0 || len(p.Shards) > 32 {
		return p, errClickHouseRestore
	}
	p.WindowStart, p.WindowEnd, p.FailureAt = p.WindowStart.UTC(), p.WindowEnd.UTC(), p.FailureAt.UTC()
	sources, targets := map[string]bool{}, map[string]bool{}
	for i, shard := range p.Shards {
		if shard.Number != i+1 || sources[shard.Source] || targets[shard.Target.ContainerID] || !shard.Target.valid() ||
			!namePattern.MatchString(shard.Source) || !namePattern.MatchString(shard.BackupID) || !hexDigestPattern.MatchString(shard.ManifestSHA256) ||
			!safeAbsolute(shard.Repository) ||
			!validUnitPath(shard.BackupPath) || shard.BackupPath == "/" ||
			(shard.ClientConfig != "" && !safeAbsolute(shard.ClientConfig)) || (shard.Mode != "full" && shard.Mode != "incremental") ||
			!validClickHouseWitnesses(shard.Witnesses, p.TargetTable) {
			return p, errClickHouseRestore
		}
		sources[shard.Source], targets[shard.Target.ContainerID] = true, true
	}
	return p, nil
}

func validClickHouseWitnesses(witnesses []ClickHouseRestoreRow, table string) bool {
	if len(witnesses) == 0 || len(witnesses) > 32 || table != "" && len(witnesses) != 1 {
		return false
	}
	seen := map[string]bool{}
	for _, row := range witnesses {
		if !sqlNamePattern.MatchString(row.Table) || seen[row.Table] || table != "" && row.Table != table ||
			!clickHouseUint(row.Rows) || !clickHouseUint(row.Checksum) || !clickHouseUint(row.Partitions) {
			return false
		}
		seen[row.Table] = true
	}
	return true
}

func clickHouseUint(s string) bool {
	value, err := strconv.ParseUint(s, 10, 64)
	return err == nil && strconv.FormatUint(value, 10) == s
}

func (p ClickHouseRestoreProfile) sourceObject() ClickHouseSnapshotProfile {
	return ClickHouseSnapshotProfile{Database: p.Database, Table: p.Table}
}

func (p ClickHouseRestoreProfile) destinationObject() ClickHouseSnapshotProfile {
	return ClickHouseSnapshotProfile{Database: p.TargetDatabase, Table: p.TargetTable}
}

type clickHouseRestoreTarget struct {
	shard   ClickHouseRestoreShard
	client  ClickHouseSnapshotProfile
	started string
	meta    SnapshotManifest
}

func (p ClickHouseRestoreProfile) resolve(ctx context.Context) (ClickHouseRestoreApproval, []clickHouseRestoreTarget, error) {
	p.ConsoleRecovery = false
	binding, err := json.Marshal(p)
	if err != nil {
		return ClickHouseRestoreApproval{}, nil, err
	}
	plan := ClickHouseRestoreApproval{Name: p.Name, RecoveryPoint: p.RecoveryPoint, Source: p.sourceObject().object(),
		Destination: p.destinationObject().object(), WindowStart: p.WindowStart, WindowEnd: p.WindowEnd, FailureAt: p.FailureAt,
		MaxRPOMS: *p.MaxRPOMS, MaxRTOMS: p.MaxRTOMS}
	targets := make([]clickHouseRestoreTarget, 0, len(p.Shards))
	var manifestSet string
	for _, shard := range p.Shards {
		target := clickHouseRestoreTarget{shard: shard, client: p.destinationObject()}
		target.client.snapshotContainer, target.client.ClientConfig = shard.Target, shard.ClientConfig
		target.started, err = target.client.incarnation(ctx)
		if err != nil {
			return plan, nil, fmt.Errorf("shard %d target identity: %w", shard.Number, err)
		}
		if err := target.isolated(ctx); err != nil {
			return plan, nil, fmt.Errorf("shard %d target isolation: %w", shard.Number, err)
		}
		binding = append(binding, '\x00')
		binding = append(binding, target.started...)
		manifestSet += shard.ManifestSHA256
		plan.Shards = append(plan.Shards, ClickHouseRestoreSummary{Mode: shard.Mode, Target: shard.Target.ContainerID[:12], Artifact: shard.ManifestSHA256[:12]})
		targets = append(targets, target)
	}
	plan.BindingSHA256, plan.ManifestSHA256 = sum(binding), sum([]byte(manifestSet))
	return plan, targets, nil
}

func (p ClickHouseRestoreProfile) pinPendingShard(target clickHouseRestoreTarget, remaining *int64) (clickHouseRestoreTarget, error) {
	shard := target.shard
	meta, err := p.pinnedClickHouseSnapshot(shard)
	if err != nil {
		return target, fmt.Errorf("shard %d snapshot: %w", shard.Number, err)
	}
	if meta.Bytes > *remaining {
		return target, fmt.Errorf("%w: shard %d", errClickHouseRestore, shard.Number)
	}
	target.meta = meta
	*remaining -= meta.Bytes
	return target, nil
}

func (p ClickHouseRestoreProfile) pinnedClickHouseSnapshot(shard ClickHouseRestoreShard) (_ SnapshotManifest, retErr error) {
	if !canonicalPrivateRecoveryDir(shard.Repository) {
		return SnapshotManifest{}, errClickHouseRestore
	}
	meta, payload, err := openSnapshot(shard.Repository, shard.BackupID)
	if err != nil {
		return meta, err
	}
	defer func() { retErr = errors.Join(retErr, payload.Close()) }()
	engine := "clickhouse"
	if shard.Mode == "incremental" {
		engine = clickHouseChainEngine
	}
	raw, err := readPrivate(filepath.Join(shard.Repository, shard.BackupID, "manifest.json"), 64<<10)
	var pinned SnapshotManifest
	if err != nil {
		return meta, err
	}
	if err := decodeSiteJSON(raw, &pinned); err != nil {
		return meta, err
	}
	if sum(raw) != shard.ManifestSHA256 || pinned != meta ||
		pinned.Engine != engine || pinned.Source != shard.Source || pinned.Image != shard.Target.Image ||
		pinned.Database != p.sourceObject().object() || pinned.CreatedAt.Before(p.WindowStart) || pinned.CreatedAt.After(p.WindowEnd) {
		return meta, errClickHouseRestore
	}
	return meta, nil
}
