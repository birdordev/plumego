//go:build linux || darwin

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testAOFPart = "appendonly.aof.1.incr.aof"

func aofCaptureFixture(t *testing.T) (string, CacheAOFRestoreProfile) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	p := CacheAOFRestoreProfile{RecoveryPoint: "nightly", Image: "redis@sha256:" + strings.Repeat("a", 64), Engine: "redis", MaxBytes: 1024}
	for i, name := range []string{"one", "two", "three"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for file, content := range map[string]string{cacheAOFManifest: "file " + testAOFPart + " seq 1 type i\n", testAOFPart: name, "unused": "not included"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		p.Shards = append(p.Shards, CacheAOFShard{Name: name, Directory: dir, Slots: []CacheSlotRange{{First: i * 16384 / 3, Last: (i+1)*16384/3 - 1}}})
	}
	return root, p
}

func writeAOFSource(t *testing.T, root string, p CacheAOFRestoreProfile) string {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "source.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCacheAOFBackupOfflineShards(t *testing.T) {
	for _, engine := range []string{"redis", "valkey"} {
		t.Run(engine, func(t *testing.T) {
			root, p := aofCaptureFixture(t)
			p.Engine = engine
			p.Image = engine + "@sha256:" + strings.Repeat("a", 64)
			src := writeAOFSource(t, root, p)
			dest := filepath.Join(root, "copy")
			receipt, err := BackupCacheAOF(t.Context(), src, dest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := BackupCacheAOF(t.Context(), src, dest); err == nil {
				t.Fatal("覆盖已有恢复集")
			}
			for _, s := range p.Shards {
				if err := os.Rename(s.Directory, s.Directory+"-offline"); err != nil {
					t.Fatal(err)
				}
				names, err := os.ReadDir(filepath.Join(dest, s.Name, "appendonlydir"))
				if err != nil || len(names) != 2 {
					t.Fatalf("制品清单异常 %v %v", names, err)
				}
			}
			profile := filepath.Join(dest, "restore.json")
			restored, err := StageCacheAOFRestore(t.Context(), profile, filepath.Join(root, "restore"))
			if err != nil || len(restored.Shards) != 3 || !reflect.DeepEqual(receipt, restored) {
				t.Fatalf("恢复集不匹配 %v %v", restored, err)
			}
			for _, s := range restored.Shards {
				if s.Files[testAOFPart] != sum([]byte(s.Name)) {
					t.Fatal("分片内容不匹配")
				}
			}
			if err := os.WriteFile(filepath.Join(dest, "three", "appendonlydir", testAOFPart), []byte("other"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := StageCacheAOFRestore(t.Context(), profile, filepath.Join(root, "tampered")); err == nil {
				t.Fatal("接受篡改分片")
			}
			if _, err := os.Stat(filepath.Join(root, "tampered")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("发布了不完整恢复集")
			}
		})
	}
}

func TestCacheAOFBackupRejectsInvalidSource(t *testing.T) {
	for _, kind := range []string{"budget", "slots", "symlink", "cancel", "missing", "pins"} {
		t.Run(kind, func(t *testing.T) {
			root, p := aofCaptureFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch kind {
			case "budget":
				p.MaxBytes = 110
			case "slots":
				p.Shards[2].Slots[0].First--
			case "pins":
				p.Shards[1].ManifestSHA256 = strings.Repeat("f", 64)
			case "cancel":
				cancel()
			case "missing", "symlink":
				path := filepath.Join(p.Shards[2].Directory, testAOFPart)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if kind == "symlink" {
					if err := os.Symlink("unused", path); err != nil {
						t.Fatal(err)
					}
				}
			}
			dest := filepath.Join(root, "backup")
			if _, err := BackupCacheAOF(ctx, writeAOFSource(t, root, p), dest); err == nil || (kind == "cancel" && !errors.Is(err, context.Canceled)) {
				t.Fatalf("无效来源处理异常 %v", err)
			}
			if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("产生了不完整备份")
			}
		})
	}
}

func TestCacheAOFBackupDetectsReplacement(t *testing.T) {
	_, p := aofCaptureFixture(t)
	shard := &p.Shards[0]
	snap, _, err := pinCacheAOFSource(t.Context(), shard, p.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(shard.Directory, testAOFPart)
	if err := os.Rename(file, file+".previous"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(shard.Name), 0600); err != nil {
		t.Fatal(err)
	}
	if err := snap.verify(shard.Directory); !errors.Is(err, errCacheAOFBackup) {
		t.Fatalf("未检测到文件替换 %v", err)
	}
}
