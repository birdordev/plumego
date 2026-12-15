package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (t clickHouseRestoreTarget) isolated(ctx context.Context) error {
	data, err := t.client.docker(ctx, "inspect", "--type=container", t.client.ContainerID).Output()
	if err != nil {
		return errors.Join(errClickHouseRestore, err)
	}
	var containers []struct {
		ID         string
		HostConfig struct {
			NetworkMode     string
			PublishAllPorts bool
			PortBindings    map[string]json.RawMessage
		}
	}
	if len(data) > 128<<10 {
		return errClickHouseRestore
	}
	if err := json.Unmarshal(data, &containers); err != nil {
		return err
	}
	if len(containers) != 1 || containers[0].ID != t.client.ContainerID || containers[0].HostConfig.NetworkMode != "none" ||
		containers[0].HostConfig.PublishAllPorts || len(containers[0].HostConfig.PortBindings) != 0 {
		return errClickHouseRestore
	}
	return nil
}

func (t clickHouseRestoreTarget) current(ctx context.Context) error {
	started, err := t.client.incarnation(ctx)
	if err != nil {
		return err
	}
	if started != t.started {
		return errClickHouseRestore
	}
	return t.isolated(ctx)
}

func (t clickHouseRestoreTarget) query(ctx context.Context, sql string) (string, error) {
	var output bytes.Buffer
	cmd := t.client.client(ctx, sql)
	cmd.Stdout = &snapshotWriter{ctx: ctx, dst: &output, limit: 8192}
	if err := cmd.Run(); err != nil {
		return "", errors.Join(errClickHouseRestore, err)
	}
	return strings.TrimSpace(output.String()), nil
}

func (t clickHouseRestoreTarget) checkEmpty(ctx context.Context) error {
	database, err := t.query(ctx, fmt.Sprintf("SELECT count() FROM system.databases WHERE name='%s'", t.client.Database))
	if err != nil {
		return err
	}
	if t.client.Table == "" {
		if database != "0" {
			return errClickHouseRestore
		}
		return nil
	}
	if database != "1" {
		return errClickHouseRestore
	}
	count, err := t.query(ctx, fmt.Sprintf("SELECT count() FROM system.tables WHERE database='%s' AND name='%s'", t.client.Database, t.client.Table))
	if err != nil {
		return err
	}
	if count != "0" {
		return errClickHouseRestore
	}
	return nil
}

func (t clickHouseRestoreTarget) verifyWitnesses(ctx context.Context) error {
	if err := t.current(ctx); err != nil {
		return err
	}
	for _, witness := range t.shard.Witnesses {
		rows, err := t.query(ctx, fmt.Sprintf("SELECT count(),toString(sum(cityHash64(tuple(*)))) FROM `%s`.`%s` SETTINGS max_threads=2",
			t.client.Database, witness.Table))
		if err != nil {
			return err
		}
		if rows != witness.Rows+"\t"+witness.Checksum {
			return errClickHouseRestore
		}
		partitions, err := t.query(ctx, fmt.Sprintf("SELECT uniqExact(partition_id) FROM system.parts WHERE active AND database='%s' AND table='%s'",
			t.client.Database, witness.Table))
		if err != nil {
			return err
		}
		if partitions != witness.Partitions {
			return errClickHouseRestore
		}
	}
	return t.current(ctx)
}

func clickHouseRestoreID(binding string, shard int) string {
	hex := sum([]byte(fmt.Sprintf("clickhouse-restore\x00%s\x00%d", binding, shard)))
	return hex[:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:32]
}

func (t clickHouseRestoreTarget) status(ctx context.Context, id string) (string, error) {
	if err := t.current(ctx); err != nil {
		return "", err
	}
	return t.query(ctx, "SELECT toString(status) FROM system.backups WHERE id='"+id+"'")
}

func (t clickHouseRestoreTarget) awaitRestore(ctx context.Context, id string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		status, err := t.status(ctx, id)
		if err != nil {
			return err
		}
		switch status {
		case "RESTORED":
			return t.verifyWitnesses(ctx)
		case "RESTORING":
		default:
			return errClickHouseRestore
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type clickHouseRestoreStage struct {
	local string
	root  string
	parts []ClickHouseChainPart
}

func (p ClickHouseRestoreProfile) shardChain(t clickHouseRestoreTarget) ClickHouseChainProfile {
	s := t.shard
	source := ClickHouseChainProfile{ClickHouseSnapshotProfile: p.sourceObject()}
	source.Name, source.Image, source.Repository, source.BackupPath = s.Source, t.meta.Image, s.Repository, s.BackupPath
	return source
}

func (p ClickHouseRestoreProfile) stageShard(ctx context.Context, t clickHouseRestoreTarget, stage, id string) (clickHouseRestoreStage, error) {
	result := clickHouseRestoreStage{local: stage}
	s := t.shard
	if s.Mode == "incremental" {
		if err := os.Mkdir(stage, 0700); err != nil {
			return result, err
		}
		source := p.shardChain(t)
		_, index, err := source.unpackChain(ctx, s.BackupID, s.ManifestSHA256, stage)
		if err != nil {
			return result, err
		}
		result.root, result.parts = index.NativeRoot, index.Parts
	} else {
		_, err := stageDatabaseArchive(ctx, s.Repository, s.BackupID, stage, "full.zip",
			func(meta SnapshotManifest) bool { return meta == t.meta })
		if err != nil {
			return result, err
		}
		result.root = filepath.Join(s.BackupPath, "plumego-restore-"+id)
		result.parts = []ClickHouseChainPart{{ID: "full", SHA256: t.meta.SHA256, Bytes: t.meta.Bytes}}
	}
	return result, nil
}

func (s clickHouseRestoreStage) upload(ctx context.Context, t clickHouseRestoreTarget) ([]string, error) {
	client := ClickHouseChainProfile{ClickHouseSnapshotProfile: t.client}
	if !validUnitPath(s.root) {
		return nil, errClickHouseRestore
	}
	if err := client.nativeFiles(ctx, "/bin/mkdir", "-m", "0700", "--", s.root).Run(); err != nil {
		return nil, errors.Join(errClickHouseRestore, err)
	}
	files := make([]string, 0, len(s.parts))
	for _, part := range s.parts {
		name := clickHouseChainZIP(part.ID)
		destination := filepath.Join(s.root, name)
		files = append(files, destination)
		if err := client.copyNativeChainBase(ctx, filepath.Join(s.local, name), destination, part.SHA256); err != nil {
			return files, err
		}
	}
	return files, nil
}

func (s clickHouseRestoreStage) verifyUpload(ctx context.Context, t clickHouseRestoreTarget) error {
	client := ClickHouseChainProfile{ClickHouseSnapshotProfile: t.client}
	for _, part := range s.parts {
		if err := client.verifyNativeChainZIP(ctx, filepath.Join(s.root, clickHouseChainZIP(part.ID)), part.SHA256); err != nil {
			return err
		}
	}
	return nil
}
