//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheAOFRestorePublishesOnlyCompletePinnedSet(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := []byte("file appendonly.aof.2.base.rdb seq 2 type b\nfile appendonly.aof.6.incr.aof seq 6 type i\n")
	const base, incremental = "appendonly.aof.2.base.rdb", "appendonly.aof.6.incr.aof"
	profile := CacheAOFRestoreProfile{RecoveryPoint: "shared-point", Engine: "redis", MaxBytes: 8192,
		Image: "redis@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	for i, name := range []string{"first", "second"} {
		source := filepath.Join(root, "source-"+name)
		if err := os.Mkdir(source, 0700); err != nil {
			t.Fatal(err)
		}
		for filename, body := range map[string][]byte{cacheAOFManifest: manifest, base: []byte(name), incremental: []byte("valid")} {
			if err := os.WriteFile(filepath.Join(source, filename), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		profile.Shards = append(profile.Shards, CacheAOFShard{Name: name, Directory: source, ManifestSHA256: sum(manifest),
			Files: map[string]string{base: sum([]byte(name)), incremental: sum([]byte("valid"))},
			Slots: []CacheSlotRange{{First: i * 8192, Last: i*8192 + 8191}}})
	}
	input, target := filepath.Join(root, "restore.json"), filepath.Join(root, "new-cache")
	fixtureJSON(t, input, profile)
	secondPart := filepath.Join(profile.Shards[1].Directory, incremental)
	if err := os.WriteFile(secondPart, []byte("wrong"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := StageCacheAOFRestore(t.Context(), input, target); !errors.Is(err, errCacheAOFRestore) {
		t.Fatalf("corrupt shard was accepted: %v", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid recovery published a partial target")
	}
	if err := os.WriteFile(secondPart, []byte("valid"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := StageCacheAOFRestore(t.Context(), input, target)
	if err != nil || len(receipt.Shards) != 2 || receipt.Bytes != int64(2*len(manifest)+21) {
		t.Fatalf("unexpected recovery receipt: %+v, %v", receipt, err)
	}
	for _, shard := range receipt.Shards {
		if data, err := os.ReadFile(filepath.Join(target, shard.Name, "appendonlydir", base)); err != nil || string(data) != shard.Name {
			t.Fatalf("shard %s output mismatched: %v", shard.Name, err)
		}
	}
	if _, err := StageCacheAOFRestore(t.Context(), input, target); err == nil {
		t.Fatal("existing target was accepted")
	}
}

func TestCacheAOFRejectsInvalidChainAndSlotOwnership(t *testing.T) {
	const valid = "file appendonly.aof.2.incr.aof seq 2 type i\n"
	pins := map[string]string{"appendonly.aof.2.incr.aof": sum(nil)}
	for _, chain := range []string{valid + valid, "file ../appendonly.aof.2.incr.aof seq 2 type i\n",
		"file appendonly.aof.2.incr.aof seq 1 type i\n", "file appendonly.aof.2.incr.aof seq 2 type h\n"} {
		if _, err := cacheAOFChain([]byte(chain), pins); err == nil {
			t.Errorf("invalid manifest accepted: %q", chain)
		}
	}
	if _, err := cacheAOFChain([]byte(valid), pins); err != nil {
		t.Fatal(err)
	}
	for _, second := range []CacheSlotRange{{First: 8191, Last: 16383}, {First: 8193, Last: 16383}, {First: 8192, Last: 16384}} {
		if cacheAOFCoversSlots([]CacheAOFShard{{Slots: []CacheSlotRange{{First: 0, Last: 8191}}}, {Slots: []CacheSlotRange{second}}}) {
			t.Errorf("invalid slot layout accepted: %+v", second)
		}
	}
}
