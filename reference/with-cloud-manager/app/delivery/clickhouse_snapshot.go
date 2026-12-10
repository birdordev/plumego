package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type ClickHouseSnapshotProfile struct {
	snapshotContainer
	Name         string `json:"name"`
	Database     string `json:"database"`
	Table        string `json:"table,omitempty"`
	BackupPath   string `json:"backup_path"`
	ClientConfig string `json:"client_config,omitempty"`
	Repository   string `json:"repository"`
	BackupID     string `json:"backup_id"`
}

var errClickHouseProfile = errors.New("invalid ClickHouse snapshot profile")

func loadClickHouseSnapshot(path string) (ClickHouseSnapshotProfile, error) {
	var p ClickHouseSnapshotProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if !namePattern.MatchString(p.Name) || !p.validObject() || !imagePattern.MatchString(p.Image) ||
		!namePattern.MatchString(p.BackupID) || privateDirectory(p.Repository) != nil {
		return p, errClickHouseProfile
	}
	return p, nil
}

func (p ClickHouseSnapshotProfile) validObject() bool {
	return sqlNamePattern.MatchString(p.Database) && p.Database != "system" && !strings.EqualFold(p.Database, "information_schema") &&
		(p.Table == "" || sqlNamePattern.MatchString(p.Table))
}

func (p ClickHouseSnapshotProfile) validSource() bool {
	return p.valid() && safeAbsolute(p.BackupPath) && p.BackupPath != "/" &&
		!strings.ContainsAny(p.BackupPath, "'\\") &&
		(p.ClientConfig == "" || safeAbsolute(p.ClientConfig))
}

func (p ClickHouseSnapshotProfile) object() string {
	if p.Table == "" {
		return p.Database
	}
	return p.Database + "." + p.Table
}

func (p ClickHouseSnapshotProfile) statementObject() string {
	if p.Table == "" {
		return "DATABASE `" + p.Database + "`"
	}
	return "TABLE `" + p.Database + "`.`" + p.Table + "`"
}

func (p ClickHouseSnapshotProfile) client(ctx context.Context, query string) *exec.Cmd {
	args := []string{"exec", p.ContainerID, "clickhouse-client"}
	if p.ClientConfig != "" {
		args = append(args, "--config-file", p.ClientConfig)
	}
	return p.docker(ctx, append(args, "--host", "127.0.0.1", "--port", "9000", "--format", "TabSeparatedRaw", "--query", query)...)
}

func BackupSiteClickHouse(ctx context.Context, profile string) (SnapshotManifest, error) {
	p, err := loadClickHouseSnapshot(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return p.backup(ctx)
}

func (p ClickHouseSnapshotProfile) backup(ctx context.Context) (SnapshotManifest, error) {
	if !p.validSource() {
		return SnapshotManifest{}, errClickHouseProfile
	}
	startedAt, err := p.incarnation(ctx)
	if err != nil {
		return SnapshotManifest{}, err
	}
	meta := SnapshotManifest{ID: p.BackupID, Engine: "clickhouse", EngineID: p.EngineID, Source: p.Name, Image: p.Image, Database: p.object()}
	return writeSnapshot(ctx, p.Repository, meta, func(out io.Writer) error {
		return p.streamBackup(ctx, startedAt, out)
	})
}

func (p ClickHouseSnapshotProfile) streamBackup(ctx context.Context, startedAt string, out io.Writer) (retErr error) {
	archive := filepath.ToSlash(filepath.Join(p.BackupPath, "plumego-"+strings.ToLower(rand.Text())+".zip"))
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := p.docker(cleanup, "exec", p.ContainerID, "/bin/rm", "-f", "--", archive).Run(); err != nil {
			retErr = errors.Join(retErr, errors.New("ClickHouse temporary archive cleanup failed"))
		}
	}()
	// 对象名、路径和文件名均由已验证字段构造。
	query := fmt.Sprintf("BACKUP %s TO File('%s')", p.statementObject(), archive)
	confirmation, err := p.client(ctx, query).Output()
	if err != nil || len(confirmation) > 8192 || !strings.HasSuffix(strings.TrimSpace(string(confirmation)), "\tBACKUP_CREATED") {
		return errors.New("ClickHouse native backup was not confirmed")
	}
	read := p.docker(ctx, "exec", p.ContainerID, "/bin/cat", "--", archive)
	read.Stdout = out
	if err := read.Run(); err != nil {
		return errors.New("ClickHouse archive transfer failed")
	}
	current, err := p.incarnation(ctx)
	if err != nil || current != startedAt {
		return errors.New("ClickHouse container changed during backup")
	}
	return nil
}

func StageClickHouseRestore(ctx context.Context, profile, destination string) (SnapshotManifest, error) {
	p, err := loadClickHouseSnapshot(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return stageDatabaseArchive(ctx, p.Repository, p.BackupID, destination, "backup.zip", func(meta SnapshotManifest) bool {
		return meta.Engine == "clickhouse" && meta.Source == p.Name && meta.Image == p.Image && meta.Database == p.object()
	})
}
