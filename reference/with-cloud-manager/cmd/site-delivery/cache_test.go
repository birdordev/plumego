//go:build linux || darwin

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestCacheAOFPrepareCommand(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "frozen")
	reports := filepath.Join(root, "reports")
	for _, dir := range []string{source, reports} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, body []byte) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	encode := func(value any) []byte {
		t.Helper()
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	write("frozen/appendonly.aof.manifest", []byte("file appendonly.aof.1.incr.aof seq 1 type i\n"))
	write("frozen/appendonly.aof.1.incr.aof", nil)
	input := write("source.json", encode(delivery.CacheAOFRestoreProfile{
		Engine: "redis", Image: "redis@sha256:" + strings.Repeat("a", 64), RecoveryPoint: "nightly", MaxBytes: 1024,
		Shards: []delivery.CacheAOFShard{{Name: "primary", Directory: source}},
	}))
	var out bytes.Buffer
	repo := filepath.Join(root, "backup")
	if err := run(t.Context(), []string{"cache-aof-backup", "-cache-aof", input, "-destination", repo}, &out); err != nil {
		t.Fatal(err)
	}
	proof := write("receipt.json", out.Bytes())
	hash := sha256.Sum256(out.Bytes())
	out.Reset()
	now := time.Now().UTC()
	target := write("target.json", encode(map[string]any{
		"name": "cache", "engine_id": "docker", "engine_socket": "/run/docker.sock", "docker_binary": "/bin/docker", "report_directory": reports,
		"max_bytes": 1024, "window_start": now.Add(-time.Second), "window_end": now, "failure_at": now, "max_rpo_ms": 1000, "max_rto_ms": 60000,
		"checks": map[string]any{"primary": map[string]int{"keys": 0}},
	}))
	dest := filepath.Join(root, "prepared")
	args := []string{"cache-aof-prepare", "-cache-aof", target, "-cache-aof-receipt", proof, "-manifest-sha256", hex.EncodeToString(hash[:]), "-destination", dest}
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "-repository") || out.Len() != 0 {
		t.Fatalf("目录漏参处理异常 %v", err)
	}
	if err := run(t.Context(), append(args, "-repository", repo), &out); err != nil {
		t.Fatal(err)
	}
	var result delivery.CacheAOFPreparedProfile
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Shards != 1 || result.ReceiptSHA256 != hex.EncodeToString(hash[:]) || strings.Contains(out.String(), root) {
		t.Fatalf("生成配置回执异常 %v", err)
	}
	info, err := os.Stat(filepath.Join(dest, "approval.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("审批配置权限异常 %v", err)
	}
}
