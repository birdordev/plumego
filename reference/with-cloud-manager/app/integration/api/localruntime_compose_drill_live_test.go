//go:build linux || darwin

package apitest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

// 使用真实的 Compose 数据库和独立卷，预检及审批前不向目标写入业务数据。
func composeRecoveryFixture(t *testing.T, socket string, blockFiles bool) siteRecoveryDrillFixture {
	t.Helper()
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" || !filepath.IsAbs(socket) {
		t.Fatal("requires a disposable control database and an absolute Docker socket path")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	dir := func(name string) string {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write := func(name string, value any) string {
		path := filepath.Join(root, name+".json")
		if err := os.WriteFile(path, []byte(workspaceJSON(t, value)), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	compose, err := exec.LookPath("docker-compose")
	if err != nil {
		t.Fatal(err)
	}
	engine := func(args ...string) string {
		t.Helper()
		return jointCommand(t, docker, append([]string{"--host", "unix://" + socket}, args...)...)
	}
	target := delivery.ComposeTarget{Binary: compose, Socket: socket, EngineID: engine("info", "--format", "{{.ID}}"), Port: 19881}
	image := engine("image", "inspect", "postgres:17-alpine", "--format", "{{index .RepoDigests 0}}")
	if !strings.HasPrefix(image, "postgres@sha256:") {
		t.Fatal("requires pinned postgres:17-alpine")
	}
	repository, bundles, site := dir("repository"), dir("bundles"), dir("website")
	override := write("isolated", map[string]any{
		"volumes":  map[string]any{"database": map[string]any{"driver": "local", "driver_opts": map[string]string{"type": "tmpfs", "device": "tmpfs", "o": "size=256m"}}},
		"services": map[string]any{"database": map[string]any{"network_mode": "none", "restart": "no"}}})
	prefix := "cm-drill-" + strings.ToLower(rand.Text()[:12])
	start := func(role string) (string, string, string) {
		name := prefix + "-" + role
		creds := name + "-credentials"
		app := delivery.Application{Name: name, Version: "v1", Template: "web-postgres", Image: "example.test/site@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz",
			Database: &delivery.Database{Image: image, Name: "site", User: "site", Credentials: creds}}
		bundle, err := delivery.PrepareCompose(app, target, bundles)
		if err != nil {
			t.Fatal(err)
		}
		folder := filepath.Dir(bundle.Profile)
		engine("volume", "create", "--opt", "type=tmpfs", "--opt", "device=tmpfs", "--opt", "o=size=1m", creds)
		t.Cleanup(func() { engine("volume", "rm", creds) })
		// 保持凭据内存卷挂载，直到数据库退出。
		holder := engine("run", "-d", "--name", creds, "--pull=never", "--network=none", "--read-only", "--tmpfs", "/var/lib/postgresql/data:size=1m", "-v", creds+":/secret", "--entrypoint", "sleep", image, "600")
		t.Cleanup(func() { engine("rm", "-fv", holder) })
		engine("exec", holder, "sh", "-ec", "umask 077; head -c 48 /dev/urandom > /secret/raw; base64 /secret/raw > /secret/password; rm /secret/raw; test -s /secret/password; chown postgres /secret/password")
		args := []string{"--project-name", name, "--env-file", filepath.Join(folder, "empty.env"), "-f", filepath.Join(folder, "compose.json"), "-f", override}
		t.Cleanup(func() { jointCompose(t, compose, socket, append(args, "down", "--volumes", "--timeout", "5")...) })
		jointCompose(t, compose, socket, append(args, "up", "--pull", "never", "--wait", "--wait-timeout", "45", "database")...)
		bundleFile := filepath.Join(folder, "bundle.json")
		db := write(role, delivery.DatabaseProfile{Name: name, Version: "v1", Bundle: bundleFile, DockerBinary: docker, BackupRoot: repository, BackupID: "db-snapshot"})
		return name, bundleFile, db
	}
	source, bundle, sourceDB := start("source")
	destination, _, destDB := start("target")
	id := engine("ps", "--no-trunc", "--filter", "label=com.docker.compose.project="+source, "--format", "{{.ID}}")
	engine("exec", "--user", "postgres", id, "psql", "-X", "-U", "site", "-d", "site", "-v", "ON_ERROR_STOP=1", "-c", "CREATE TABLE sample(id bigint PRIMARY KEY, value text); INSERT INTO sample VALUES(1,'joint-data')")
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("joint-site"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	window := time.Now().UTC()
	files := write("files", delivery.FilesBackupProfile{Name: source, Root: site, Repository: repository, BackupID: "site-files"})
	if _, err := delivery.BackupWebsiteFiles(ctx, files); err != nil {
		t.Fatal(err)
	}
	if _, err := delivery.BackupPostgresStream(ctx, sourceDB); err != nil {
		t.Fatal(err)
	}
	point, err := delivery.RecordSiteRecoveryPoint(ctx, write("point", delivery.SiteRecoveryProfile{ID: "joint", Repository: repository, Bundle: bundle, FilesBackup: "site-files", DatabaseBackup: "db-snapshot", WindowStart: window, WindowEnd: time.Now().UTC()}))
	if err != nil {
		t.Fatal(err)
	}
	key, maxRPO := int64(1), int64(120000)
	if !blockFiles {
		maxRPO = 0
	}
	profile := write("drill", delivery.SiteRecoveryDrillProfile{Name: destination, Version: "v1", Repository: repository, PointID: "joint", PointSHA256: point.SHA256, DatabaseProfile: destDB,
		Destination: filepath.Join(dir("restore"), "result"), FailureAt: time.Now().UTC(), MaxRPOMillis: &maxRPO, MaxRTOMillis: 180000,
		FileSample: "index.html", FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("joint-site"))),
		DatabaseSample:  delivery.SiteRowProbe{Table: "sample", KeyColumn: "id", Key: &key, Column: "value", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("joint-data")))},
		ConsoleRecovery: true, ProtectUntil: time.Now().UTC().Truncate(time.Second).Add(time.Hour)})
	plan, err := delivery.PlanSiteRecoveryDrill(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	op, err := localruntime.SiteRecoveryDrillOperationPlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	file := write("operation", localruntime.OperationInput{ID: "00000000-0000-4000-8000-000000000179", Plan: op})
	return siteRecoveryDrillFixture{Profile: profile, Plan: file, ObjectivesMet: blockFiles, BlockFiles: blockFiles, loseReceipt: !blockFiles}
}

func jointCompose(t *testing.T, compose, socket string, args ...string) {
	t.Helper()
	jointCommand(t, "env", append([]string{"DOCKER_HOST=unix://" + socket, compose}, args...)...)
}

func jointCommand(t *testing.T, bin string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir()}

	output, err := cmd.Output()
	if err != nil {
		action := args[0]
		if bin == "env" {
			action = "compose"
		} else if action == "--host" {
			action = args[2]
		}
		t.Fatalf("isolated recovery fixture %s %s: %v", filepath.Base(bin), action, err)
	}
	return strings.TrimSpace(string(output))
}
