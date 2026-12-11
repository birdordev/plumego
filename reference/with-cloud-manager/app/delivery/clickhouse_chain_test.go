package delivery

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClickHouseChainRestoreChecksManifestAndAllParts(t *testing.T) {
	stage, repo, target := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{repo, target} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	profile := ClickHouseChainProfile{ClickHouseSnapshotProfile: ClickHouseSnapshotProfile{
		Name: "analytics", Database: "events", Table: "daily", Repository: repo, BackupPath: "/var/lib/clickhouse/backups", BackupID: "delta",
		snapshotContainer: snapshotContainer{EngineID: "engine", EngineSocket: "/run/docker.sock", DockerBinary: "/usr/bin/docker",
			ContainerID: strings.Repeat("a", 64), Image: "clickhouse/clickhouse-server@sha256:" + strings.Repeat("b", 64)},
	}}
	index := ClickHouseChainIndex{NativeRoot: profile.nativeRoot("base")}
	for _, id := range []string{"base", "delta"} {
		data := []byte("archive " + id)
		index.Parts = append(index.Parts, ClickHouseChainPart{ID: id, SHA256: sum(data), Bytes: int64(len(data))})
		if err := os.WriteFile(filepath.Join(stage, clickHouseChainZIP(id)), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest, err := writeSnapshot(t.Context(), repo, SnapshotManifest{ID: "delta", Engine: clickHouseChainEngine,
		Source: profile.Name, Image: profile.Image, Database: profile.object()}, func(dst io.Writer) error {
		return writeClickHouseChain(t.Context(), stage, index, dst)
	})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(stage, "profile.json")
	fixtureJSON(t, file, profile)
	raw, err := os.ReadFile(filepath.Join(repo, "delta", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(target, "restore")
	if _, err := StageClickHouseChainRestore(t.Context(), file, dest, strings.Repeat("f", 64)); !errors.Is(err, errClickHouseChain) {
		t.Fatalf("unpinned chain accepted: %v", err)
	}
	receipt, err := StageClickHouseChainRestore(t.Context(), file, dest, sum(raw))
	if err != nil || receipt.Manifest != manifest || len(receipt.Chain.Parts) != 2 {
		t.Fatalf("stage self-contained chain: %+v %v", receipt, err)
	}
	for _, id := range []string{"base", "delta"} {
		body, err := os.ReadFile(filepath.Join(dest, clickHouseChainZIP(id)))
		if err != nil || string(body) != "archive "+id {
			t.Fatalf("chain part %s: %q %v", id, body, err)
		}
	}
}

func TestClickHouseKeeperRejectsUnexpectedMember(t *testing.T) {
	target := keeperRecoveryTarget{members: map[string]bool{"r1": true, "r2": true}}
	if !target.validMembers("r2\nr1", 2) || target.validMembers("r1\nforeign", 2) ||
		target.validMembers("r1\nr1", 2) || target.validMembers("r1", 2) {
		t.Fatal("unexpected replica roster was accepted")
	}
}
