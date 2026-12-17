//go:build linux

package apitest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

// 仅显式指定可丢弃的 Docker 引擎、数据库和两个本地镜像时运行。
func TestGeneratedCacheAOFRecovery(t *testing.T) {
	socket := os.Getenv("CMP_TEST_AOF_SOCKET")
	if socket == "" {
		t.Skip("requires a disposable Docker socket")
	}
	if !filepath.IsAbs(socket) || os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("provide a disposable Docker socket and PostgreSQL database")
	}
	binary, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	for _, engine := range []string{"redis", "valkey"} {
		image := os.Getenv("CMP_TEST_" + strings.ToUpper(engine) + "_IMAGE")
		if !regexp.MustCompile("^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$").MatchString(image) {
			t.Fatalf("pin a local %s image by digest", engine)
		}
		for _, mode := range []string{"api", "console"} {
			t.Run(engine+"-"+mode, func(t *testing.T) {
				file := generateAOFProfile(t, binary, socket, engine, image, mode == "console")
				if mode == "console" {
					verifyLiveCacheAOFConsole(t, file)
				} else {
					verifyCacheAOFRecoveryAPI(t, file)
				}
			})
		}
	}
}

func generateAOFProfile(t *testing.T, binary, socket, engine, image string, console bool) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	maxRPO := int64(120000)
	p := delivery.CacheAOFApprovalProfile{
		Name: "aof-" + strings.ToLower(rand.Text()[:12]), DockerBinary: binary, EngineSocket: socket,
		ReportDirectory: filepath.Join(root, "reports"), ConsoleRecovery: console, MaxRPOMS: &maxRPO, MaxRTOMS: 300000,
		CacheAOFRestoreProfile: delivery.CacheAOFRestoreProfile{RecoveryPoint: "test-point", Image: image, Engine: engine, MaxBytes: 16 << 20},
		Checks:                 make(map[string]delivery.CacheAOFReadBack),
	}
	if err := os.Mkdir(p.ReportDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	p.EngineID = cacheAOFDocker(t, p, "info", "--format", "{{.ID}}")
	cacheAOFDocker(t, p, "image", "inspect", "--format", "{{.Id}}", image)
	p.NetworkID = cacheAOFDocker(t, p, "network", "create", "--internal", "--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated", "--label", "dev.plumego.cache-aof.destination="+p.Name, p.Name)
	t.Cleanup(func() { cleanupAOFTest(t, p) })
	p.WindowStart = time.Now().UTC()
	// 三组哈希标签分别归属槽位 3300、7365 和 15495。
	for i, tag := range []string{"b", "c", "a"} {
		shard, check := generateAOFShard(t, p, root, i, tag)
		p.Shards = append(p.Shards, shard)
		p.Checks[shard.Name] = check
	}
	p.WindowEnd = time.Now().UTC()
	p.FailureAt = p.WindowEnd
	source := filepath.Join(root, "source.json")
	if err := os.WriteFile(source, []byte(workspaceJSON(t, p.CacheAOFRestoreProfile)), 0600); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(root, "backup")
	receipt, err := delivery.BackupCacheAOF(t.Context(), source, local)
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(root, "relocated")
	if err := os.Rename(local, remote); err != nil {
		t.Fatal(err)
	}
	// 模拟源站已离线，迁入端仅保留制品和独立回执。
	for _, shard := range p.Shards {
		if err := os.Rename(shard.Directory, shard.Directory+".offline"); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{source, filepath.Join(remote, "restore.json")} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	proof := filepath.Join(root, "receipt.json")
	body := []byte(workspaceJSON(t, receipt))
	if err := os.WriteFile(proof, body, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	p.Shards = nil
	target := filepath.Join(root, "target.json")
	if err := os.WriteFile(target, []byte(workspaceJSON(t, p)), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "prepared")
	prepared, err := delivery.PrepareCacheAOFProfile(t.Context(), target, remote, proof, hex.EncodeToString(digest[:]), dest)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dest, "approval.json")
	plan, err := delivery.PrepareCacheAOFRestore(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Valid() || plan.BindingSHA256 != prepared.BindingSHA256 || prepared.Bytes != receipt.Bytes || prepared.Shards != 3 {
		t.Fatal("迁入结果与目标预检不一致")
	}
	return file
}

func generateAOFShard(t *testing.T, p delivery.CacheAOFApprovalProfile, root string, i int, tag string) (delivery.CacheAOFShard, delivery.CacheAOFReadBack) {
	t.Helper()
	name := "part-" + strconv.Itoa(i)
	dir := filepath.Join(root, name)
	id := cacheAOFDocker(t, p, "run", "-d", "--pull=never", "--network=none", "--read-only", "--volume", "/data",
		"--label", "dev.plumego.test.source="+p.Name, p.Image, p.Engine+"-server", "--dir", "/data", "--save", "", "--appendonly", "yes", "--appendfsync", "always", "--bind", "127.0.0.1")
	cli := func(args ...string) string {
		return cacheAOFDocker(t, p, append([]string{"exec", id, p.Engine + "-cli", "--raw"}, args...)...)
	}
	check := delivery.CacheAOFReadBack{Keys: new(int64(2))}
	for j, expiry := range []int64{-1, time.Now().Add(time.Hour).UnixMilli()} {
		key := fmt.Sprintf("test:{%s}:%d", tag, j)
		args := []string{"SET", key, name}
		if expiry > 0 {
			args = append(args, "PXAT", strconv.FormatInt(expiry, 10))
		}
		if cli(args...) != "OK" {
			t.Fatal("failed to persist source sample")
		}
		sum := cli("EVAL_RO", "return redis.sha1hex(redis.call('DUMP',KEYS[1]))", "1", key)
		check.Witnesses = append(check.Witnesses, delivery.CacheAOFWitness{Key: key, Type: "string", DumpSHA1: sum, ExpiryMS: expiry})
	}
	if i == 0 {
		repo := filepath.Join(root, "snapshots")
		if err := os.Mkdir(repo, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(root, "snapshot.json")
		spec := map[string]string{"name": name, "engine": p.Engine, "image": p.Image, "engine_socket": p.EngineSocket, "engine_id": p.EngineID, "container_id": id, "docker_binary": p.DockerBinary, "repository": repo, "backup_id": "source"}
		if err := os.WriteFile(file, []byte(workspaceJSON(t, spec)), 0600); err != nil {
			t.Fatal(err)
		}
		manifest, err := delivery.BackupSiteCache(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Engine != p.Engine || manifest.Bytes < 16 || len(manifest.SHA256) != 64 {
			t.Fatal("incomplete RDB snapshot")
		}
	}
	cacheAOFDocker(t, p, "stop", id)
	cacheAOFDocker(t, p, "cp", id+":/data/appendonlydir", dir)
	cacheAOFDocker(t, p, "rm", "-v", id)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	shard := delivery.CacheAOFShard{Name: name, Directory: dir, Slots: []delivery.CacheSlotRange{{First: i * 16384 / 3, Last: (i+1)*16384/3 - 1}}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			t.Fatal("unexpected source entry")
		}
		path := filepath.Join(dir, entry.Name())
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return shard, check
}

func cleanupAOFTest(t *testing.T, p delivery.CacheAOFApprovalProfile) {
	t.Helper()
	run := func(args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, p.DockerBinary, append([]string{"--host", "unix://" + p.EngineSocket}, args...)...).Output()
		if err != nil {
			t.Errorf("cleanup %s: %v", args[0], err)
			return ""
		}
		return string(out)
	}
	for _, filter := range []string{"name=^/" + p.Name + "-aof-0[123]$", "label=dev.plumego.test.source=" + p.Name} {
		for _, id := range strings.Fields(run("ps", "-aq", "--no-trunc", "--filter", filter)) {
			run("rm", "-fv", id)
		}
	}
	run("network", "rm", p.NetworkID)
}
