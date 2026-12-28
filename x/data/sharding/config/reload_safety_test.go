package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const minimalConfig = `{"shards":[{"name":"s","primary":{"driver":"sqlite3","database":"test"}}],"sharding_rules":[{"table_name":"users","shard_key_column":"id","strategy":"hash"}]}`

func TestConfigDefaultsAndAtomicOverrides(t *testing.T) {
	cfg, err := LoadFromJSON([]byte(minimalConfig))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultShardIndex != -1 || cfg.CrossShardPolicy != "deny" || !cfg.EnableMetrics || cfg.LogLevel != "info" {
		t.Fatal("unsafe defaults")
	}
	explicit, err := LoadFromJSON([]byte(strings.Replace(minimalConfig, "{", `{"default_shard_index":0,"enable_metrics":false,`, 1)))
	if err != nil || explicit.DefaultShardIndex != 0 || explicit.EnableMetrics {
		t.Fatalf("explicit values lost: %v", err)
	}
	t.Setenv("DB_SHARD_CROSS_SHARD_POLICY", "first")
	t.Setenv("DB_SHARD_DEFAULT_INDEX", "invalid")
	if err := cfg.MergeWithEnv(); err == nil || cfg.CrossShardPolicy != "deny" {
		t.Fatal("partial environment override")
	}
}

func TestWatcherRecoversAfterInvalidFileAndCallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shards.json")
	if err := os.WriteFile(path, []byte(minimalConfig), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB_SHARD_LOG_LEVEL", "bad")
	if _, err := NewConfigWatcher(path); err == nil {
		t.Fatal("invalid initial overrides accepted")
	}
	t.Setenv("DB_SHARD_LOG_LEVEL", "warn")
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		w, err := NewConfigReloader(path, nil, WithWatchInterval(time.Second), WithOnChange(nil), WithOnChange(func(*ShardingConfig) {
			if calls == 0 {
				panic("private data")
			}
		}))
		if err != nil {
			t.Fatal(err)
		}
		w.OnChange(func(*ShardingConfig) { calls++ })
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			if err := w.Start(ctx); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		defer w.Stop()
		update := func(data string) {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			w.watcher.mu.RLock()
			next := w.watcher.lastMod.Add(time.Minute)
			w.watcher.mu.RUnlock()
			if err := os.Chtimes(path, next, next); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			synctest.Wait()
		}
		update("{")
		if w.LastError() == nil || calls != 0 || w.Get().LogLevel != "warn" {
			t.Fatal("invalid file published or failure lost")
		}
		update(minimalConfig)
		if err := w.LastError(); err == nil || strings.Contains(err.Error(), "private") || calls != 1 {
			t.Fatalf("callback isolation: %v calls=%d", err, calls)
		}
		update(minimalConfig)
		if w.LastError() != nil || calls != 2 {
			t.Fatal("recovery did not clear failure")
		}
	})
}
