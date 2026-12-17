//go:build linux || darwin

package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func aofViewFixture(t *testing.T, variant string) (string, string) {
	t.Helper()
	root, p := aofCaptureFixture(t)
	cfg := struct {
		CacheAOFRestoreProfile
		Views map[string]string `json:"cluster_views"`
	}{p, make(map[string]string)}
	for i, shard := range cfg.Shards {
		cfg.Shards[i].Slots = nil
		var rows []string
		for j, slots := range []string{"0-5460", "5461-10921", "10922-16383"} {
			flags := "master"
			if i == j {
				flags = "myself,master"
			}
			if i == 1 {
				switch variant {
				case "identity":
					if j == 1 {
						flags = "master"
					} else if j == 2 {
						flags = "myself,master"
					}
				case "fail":
					if j == 0 {
						flags = "master,fail"
					}
				case "migration":
					if j == 1 {
						slots += " [7000->-" + strings.Repeat("a", 40) + "]"
					}
				case "disagree":
					if j == 1 {
						slots = "5461-11000"
					} else if j == 2 {
						slots = "11001-16383"
					}
				}
			}
			if variant == "overlap" && j == 1 {
				slots = "5460-10921"
			}
			if variant == "gap" && j == 1 {
				slots = "5462-10921"
			}
			rows = append(rows, fmt.Sprintf("%040x 10.1.2.%d:6379@16379 %s - 0 0 %d connected %s", j+1, j+1, flags, j+1, slots))
		}
		parent := 1
		if variant == "reparent" && i == 1 {
			parent = 2
		}
		rows = append(rows, fmt.Sprintf("%040x 10.1.2.4:6379@16379 slave %040x 0 0 1 connected", 4, parent))
		path := filepath.Join(root, shard.Name+".nodes")
		raw := strings.Join(append(rows[i:], rows[:i]...), "\r\n") + "\r\n"
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg.Views[shard.Name] = path
	}
	if variant == "mix" {
		cfg.Shards[0].Slots = []CacheSlotRange{{0, 5460}}
	}
	if variant == "missing" {
		delete(cfg.Views, "one")
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "capture.json")
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	return root, file
}

func TestCacheAOFBackupDerivesSlotsFromPrimaryViews(t *testing.T) {
	root, file := aofViewFixture(t, "")
	dest := filepath.Join(root, "backup")
	receipt, err := BackupCacheAOF(t.Context(), file, dest)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range receipt.Shards {
		expected := []CacheSlotRange{{i * 16384 / 3, (i+1)*16384/3 - 1}}
		if !reflect.DeepEqual(s.Slots, expected) {
			t.Fatalf("分片槽位错误 %+v", s)
		}
	}
	path := filepath.Join(dest, "restore.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"10.1.2.", "cluster_views", ".nodes", fmt.Sprintf("%040x", 1)} {
		if strings.Contains(string(raw), private) {
			t.Fatal("恢复配置包含原始拓扑信息")
		}
	}
	restored, err := StageCacheAOFRestore(t.Context(), path, filepath.Join(root, "restored"))
	if err != nil || !reflect.DeepEqual(receipt, restored) {
		t.Fatalf("恢复回执不一致 %v", err)
	}
}

func TestCacheAOFBackupRejectsUnstableTopology(t *testing.T) {
	for _, variant := range []string{"identity", "fail", "migration", "disagree", "overlap", "gap", "reparent", "mix", "missing"} {
		t.Run(variant, func(t *testing.T) {
			root, file := aofViewFixture(t, variant)
			dest := filepath.Join(root, "backup")
			if _, err := BackupCacheAOF(t.Context(), file, dest); err == nil {
				t.Fatal("错误接受不一致的拓扑")
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("拒绝后目标目录异常 %v", err)
			}
		})
	}
}
