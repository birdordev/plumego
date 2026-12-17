//go:build linux || darwin

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCacheAOFPrepareRelocatedBackup(t *testing.T) {
	for _, engine := range []string{"redis", "valkey"} {
		t.Run(engine, func(t *testing.T) {
			root, p := aofCaptureFixture(t)
			root, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			p.Engine = engine
			p.Image = engine + "@sha256:" + strings.Repeat("a", 64)
			backup := filepath.Join(root, "backup")
			receipt, err := BackupCacheAOF(t.Context(), writeAOFSource(t, root, p), backup)
			if err != nil {
				t.Fatal(err)
			}
			repo := filepath.Join(root, "relocated")
			if err := os.Rename(backup, repo); err != nil {
				t.Fatal(err)
			}
			// 随附路径不可信，不能依赖原机的恢复配置。
			if err := os.WriteFile(filepath.Join(repo, "restore.json"), []byte("invalid"), 0600); err != nil {
				t.Fatal(err)
			}
			reports := filepath.Join(root, "reports")
			if err := os.Mkdir(reports, 0700); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			budget := int64(60000)
			cfg := CacheAOFApprovalProfile{Name: "isolated", DockerBinary: "/bin/docker", EngineSocket: "/run/docker.sock", EngineID: "fixture",
				NetworkID: strings.Repeat("b", 64), ReportDirectory: reports, ConsoleRecovery: true, MaxRPOMS: &budget, MaxRTOMS: 600000,
				WindowStart: now.Add(-time.Minute), WindowEnd: now.Add(-time.Second), FailureAt: now, Checks: map[string]CacheAOFReadBack{}}
			cfg.MaxBytes = receipt.Bytes
			for i, tag := range []string{"b", "c", "a"} {
				cfg.Checks[p.Shards[i].Name] = CacheAOFReadBack{Keys: new(int64(1)), Witnesses: []CacheAOFWitness{{Key: "private:{" + tag + "}", Type: "string", DumpSHA1: strings.Repeat("d", 40), ExpiryMS: -1}}}
			}
			write := func(path string, value any) string {
				t.Helper()
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				raw = append(raw, '\n')
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
				return sum(raw)
			}
			proof := filepath.Join(root, "receipt.json")
			digest := write(proof, receipt)
			target := filepath.Join(root, "target.json")
			write(target, cfg)
			dest := filepath.Join(root, "prepared")
			result, err := PrepareCacheAOFProfile(t.Context(), target, repo, proof, digest, dest)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dest, "approval.json")
			profile, err := loadCacheAOFApproval(path)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := profile.approval()
			if err != nil || !plan.Valid() || plan.BindingSHA256 != result.BindingSHA256 || result.Bytes != receipt.Bytes || result.Shards != 3 || result.ReceiptSHA256 != digest {
				t.Fatalf("审批绑定不一致 %+v %v", result, err)
			}
			enrolled, err := DescribeCacheAOFRecovery(path)
			if err != nil || enrolled == nil || *enrolled != plan.ConsoleTarget() {
				t.Fatalf("控制台登记不一致 %v", err)
			}
			for _, shard := range profile.Shards {
				if shard.Directory != filepath.Join(repo, shard.Name, "appendonlydir") {
					t.Fatal("没有使用迁入目录")
				}
			}
			output, err := json.Marshal(result)
			if err != nil || strings.Contains(string(output), root) || strings.Contains(string(output), "private:") {
				t.Fatal("离线回执泄漏私有配置")
			}
			if _, err := PrepareCacheAOFProfile(t.Context(), target, repo, proof, digest, dest); err == nil {
				t.Fatal("覆盖已发布配置")
			}
			reject := func(ctx context.Context, pin string) {
				t.Helper()
				dir := filepath.Join(root, "rejected")
				if _, err := PrepareCacheAOFProfile(ctx, target, repo, proof, pin, dir); err == nil {
					t.Fatal("接受异常制品")
				}
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("失败后残留审批目录")
				}
				stages, err := filepath.Glob(filepath.Join(root, ".aof-profile-*"))
				if err != nil || len(stages) != 0 {
					t.Fatal("未清理暂存目录")
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			reject(ctx, digest)
			reject(t.Context(), strings.Repeat("e", 64))
			receipt.Shards[1].Bytes++
			reject(t.Context(), write(proof, receipt))
			receipt.Shards[1].Bytes--
			write(proof, receipt)
			cfg.RecoveryPoint = "another"
			write(target, cfg)
			reject(t.Context(), digest)
			cfg.RecoveryPoint = ""
			cfg.MaxBytes--
			write(target, cfg)
			reject(t.Context(), digest)
			cfg.MaxBytes++
			write(target, cfg)
			if err := os.WriteFile(filepath.Join(profile.Shards[2].Directory, testAOFPart), []byte("wrong"), 0600); err != nil {
				t.Fatal(err)
			}
			reject(t.Context(), digest)
			// 已加载的分片无需重新读源，尚未启动的分片仍须逐份核验。
			nodes := []cacheAOFNode{{status: "running"}, {status: "running"}, {status: "created"}}
			if _, err := profile.readArtifacts(t.Context(), "", profile.pendingShards(nodes)); err == nil {
				t.Fatal("接受损坏的待恢复分片")
			}
			nodes[2].status = "running"
			if _, err := profile.readArtifacts(t.Context(), "", profile.pendingShards(nodes)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
