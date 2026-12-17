//go:build linux || darwin

package delivery

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func aofBundleRepository(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1}))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func aofBundleFixture(t *testing.T, engine string) (CacheAOFBundle, string, CacheAOFReceipt) {
	t.Helper()
	root, p := aofCaptureFixture(t)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	p.Engine = engine
	p.Image = engine + "@sha256:" + strings.Repeat("b", 64)
	dir := filepath.Join(root, "backup")
	receipt, err := BackupCacheAOF(t.Context(), writeAOFSource(t, root, p), dir)
	if err != nil {
		t.Fatal(err)
	}
	proof := filepath.Join(root, "proof.json")
	writeRepositoryFixtureJSON(t, proof, receipt)
	raw, err := os.ReadFile(proof)
	if err != nil {
		t.Fatal(err)
	}
	b := CacheAOFBundle{Name: "orders", BackupID: "daily", Repository: aofBundleRepository(t), Receipt: proof, ReceiptSHA256: sum(raw)}
	return b, dir, receipt
}

func TestCacheAOFBundle(t *testing.T) {
	for _, engine := range []string{"redis", "valkey"} {
		t.Run(engine, func(t *testing.T) {
			b, dir, r := aofBundleFixture(t, engine)
			ctx := t.Context()
			if err := os.WriteFile(filepath.Join(dir, "one", "appendonlydir", "other"), []byte("excluded"), 0600); err != nil {
				t.Fatal(err)
			}
			meta, err := b.Export(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if !selfContainedSnapshot(meta) || meta.EngineID != engine || meta.Bytes <= r.Bytes {
				t.Fatal(meta)
			}
			snap := filepath.Join(b.Repository, b.BackupID)
			manifest, err := os.ReadFile(filepath.Join(snap, "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			pin := sum(manifest)
			payload := filepath.Join(snap, "payload")
			body, err := os.ReadFile(payload)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(body, []byte("excluded")) || bytes.Contains(body, []byte(dir)) {
				t.Fatal("携带无关文件或源路径")
			}
			out := filepath.Join(filepath.Dir(dir), "restored")
			reject := func(ctx context.Context, request CacheAOFBundle, sha string) {
				t.Helper()
				if _, err := request.Import(ctx, sha, out); err == nil {
					t.Fatal("错误请求成功")
				}
				if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("失败后发布了目录: %v", err)
				}
			}
			reject(ctx, b, strings.Repeat("a", 64))
			bad := b
			bad.Name = "other"
			reject(ctx, bad, pin)
			bad = b
			bad.ReceiptSHA256 = strings.Repeat("c", 64)
			reject(ctx, bad, pin)
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			reject(canceled, b, pin)
			i := bytes.LastIndex(body, []byte("three\x00"))
			if i < 0 {
				t.Fatal("缺少第三分片")
			}
			body[i] ^= 1
			if err := os.WriteFile(payload, body, 0600); err != nil {
				t.Fatal(err)
			}
			reject(ctx, b, pin)
			body[i] ^= 1
			if err := os.WriteFile(payload, body, 0600); err != nil {
				t.Fatal(err)
			}
			restored, err := b.Import(ctx, pin, out)
			if err != nil || !reflect.DeepEqual(restored, r) {
				t.Fatal(err, restored)
			}
			if _, err := b.Import(ctx, pin, out); err == nil {
				t.Fatal("覆盖已有恢复目录")
			}
			b.BackupID = "next"
			if err := os.WriteFile(filepath.Join(dir, "three", "appendonlydir", testAOFPart), []byte("xxxxx"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Export(ctx, dir); err == nil {
				t.Fatal("导出了损坏的分片")
			}
			if _, err := os.Stat(filepath.Join(b.Repository, b.BackupID)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}

func TestLiveCacheAOFBundleTransfer(t *testing.T) {
	binary := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(binary) {
		t.Skip("需要指定本地 rclone")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			config := prepareRemoteCatalogServer(t, binary, backend, root)
			file := filepath.Join(root, "transfer.json")
			for _, engine := range []string{"redis", "valkey"} {
				b, dir, r := aofBundleFixture(t, engine)
				if _, err := b.Export(ctx, dir); err != nil {
					t.Fatal(err)
				}
				transfer := SnapshotTransfer{Rclone: binary, Config: config, Backend: backend, Remote: "encrypted", Prefix: engine, Repository: b.Repository, BackupID: b.BackupID}
				writeRepositoryFixtureJSON(t, file, transfer)
				sent, err := TransferSnapshot(ctx, file)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(b.Repository, filepath.Join(root, engine+"-offline")); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(dir, dir+".offline"); err != nil {
					t.Fatal(err)
				}
				b.Repository = aofBundleRepository(t)
				transfer.Repository = b.Repository
				writeRepositoryFixtureJSON(t, file, transfer)
				if _, err := FetchSnapshot(ctx, file, sent.ManifestSHA256); err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(filepath.Dir(dir), "restored")
				restored, err := b.Import(ctx, sent.ManifestSHA256, out)
				if err != nil || !reflect.DeepEqual(r, restored) {
					t.Fatal(err, restored)
				}
				for _, shard := range restored.Shards {
					data, err := os.ReadFile(filepath.Join(out, shard.Name, "appendonlydir", testAOFPart))
					if err != nil || sum(data) != shard.Files[testAOFPart] {
						t.Fatal(shard.Name, err)
					}
				}
			}
		})
	}
}
