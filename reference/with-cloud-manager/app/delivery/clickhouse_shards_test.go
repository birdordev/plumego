//go:build linux || darwin

package delivery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClickHouseShardsRestorePublishesOnlyCompleteSet(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(root, "repository")
	if err := os.Mkdir(repository, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	profile := ClickHouseShardsProfile{RecoveryPoint: "point-one", Database: "app", Table: "events", ShardCount: 2,
		Image:       "example.invalid/clickhouse@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		WindowStart: now.Add(-time.Minute), WindowEnd: now.Add(time.Minute), MaxBytes: 1024}
	names := []string{"first", "second"}
	for i, name := range names {
		manifest := SnapshotManifest{ID: name, Engine: "clickhouse", Source: name, Image: profile.Image, Database: "app.events"}
		if _, err := createRepositoryFixture(t.Context(), repository, manifest, name); err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(repository, name, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		profile.Shards = append(profile.Shards, ClickHouseShard{Number: i + 1, Source: name, Repository: repository,
			BackupID: name, ManifestSHA256: sum(body)})
	}
	pinned := filepath.Join(root, "restore.json")
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pinned, data, 0600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "target")
	payload := filepath.Join(repository, "second", "payload")
	if err := os.WriteFile(payload, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := StageClickHouseShardsRestore(t.Context(), pinned, destination); err == nil {
		t.Fatal("corrupt shard was accepted")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("incomplete recovery set was published")
	}
	if err := os.WriteFile(payload, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := StageClickHouseShardsRestore(t.Context(), pinned, destination)
	if err != nil || len(receipt.Shards) != 2 || receipt.Bytes != 11 {
		t.Fatalf("incorrect shard receipt: %+v, %v", receipt, err)
	}
	for i, shard := range receipt.Shards {
		got, err := os.ReadFile(filepath.Join(destination, shard.Archive))
		if err != nil || string(got) != names[i] {
			t.Fatalf("incorrect archive for shard %d: %q, %v", shard.Number, got, err)
		}
	}
	if _, err := StageClickHouseShardsRestore(t.Context(), pinned, destination); err == nil {
		t.Fatal("existing recovery directory was overwritten")
	}
}
