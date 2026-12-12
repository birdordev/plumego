package delivery

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type runtimeTarEntry struct {
	name   string
	kind   byte
	mode   int64
	data   []byte
	target string
}

func TestProjectRuntimeInstallPinsVersionsAndReconciles(t *testing.T) {
	p, profile, files := runtimeInstallFixture(t)
	ctx := t.Context()
	first := writeRuntimeProfile(t, p, profile, files)
	if _, err := InstallProjectRuntime(ctx, profile, strings.Repeat("0", 64)); err == nil {
		t.Fatal("an unapproved plan was accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := InstallProjectRuntime(cancelled, profile, first.PlanSHA256); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled installation did not stop: %v", err)
	}
	results := make(chan ProjectRuntimeInstallReceipt, 2)
	failures := make(chan error, 2)
	for range 2 {
		go func() {
			receipt, err := InstallProjectRuntime(ctx, profile, first.PlanSHA256)
			results <- receipt
			failures <- err
		}()
	}
	installed := <-results
	if err := <-failures; err != nil {
		t.Fatal(err)
	}
	if other := <-results; other != installed {
		t.Fatalf("repeat install returned another receipt: %+v", other)
	}
	if err := <-failures; err != nil {
		t.Fatal(err)
	}
	if installed.RuntimeSHA256 != sum(files[0].data) || !hexDigestPattern.MatchString(installed.TreeSHA256) {
		t.Fatalf("invalid runtime receipt: %+v", installed)
	}
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(installed.Binary), "alias")); err != nil || string(data) != "dependency" {
		t.Fatalf("relative link was not installed: %q %v", data, err)
	}
	p.Version = "2.0.0"
	second := writeRuntimeProfile(t, p, profile, files)
	if _, err := InstallProjectRuntime(ctx, profile, first.PlanSHA256); err == nil {
		t.Fatal("a plan for another version was accepted")
	}
	if newer, err := InstallProjectRuntime(ctx, profile, second.PlanSHA256); err != nil || newer.Binary == installed.Binary {
		t.Fatalf("parallel version install failed: %+v %v", newer, err)
	}
	p.Version = "1.0.0"
	first = writeRuntimeProfile(t, p, profile, files)
	dep := filepath.Join(filepath.Dir(installed.Binary), "../lib/data")
	if err := os.WriteFile(dep, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallProjectRuntime(ctx, profile, first.PlanSHA256); err == nil {
		t.Fatal("drift in a runtime dependency was accepted")
	}
	files[1].data = []byte("new package")
	different := writeRuntimeProfile(t, p, profile, files)
	if _, err := InstallProjectRuntime(ctx, profile, different.PlanSHA256); err == nil {
		t.Fatal("an installed version was replaced")
	}
	if data, err := os.ReadFile(dep); err != nil || string(data) != "changed" {
		t.Fatalf("existing installation was modified: %q %v", data, err)
	}
}

func TestProjectRuntimeInstallRejectsChangedArchiveAndUnsupportedEntries(t *testing.T) {
	p, profile, files := runtimeInstallFixture(t)
	first := writeRuntimeProfile(t, p, profile, files)
	if err := os.WriteFile(p.Archive, append(runtimeTestArchive(t, files), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallProjectRuntime(t.Context(), profile, first.PlanSHA256); err == nil {
		t.Fatal("installation accepted a changed archive")
	}
	for _, tt := range []struct {
		name  string
		entry runtimeTarEntry
	}{
		{"traversal", runtimeTarEntry{name: "distribution/../outside", kind: tar.TypeReg, mode: 0644}},
		{"duplicate", files[1]},
		{"hardlink", runtimeTarEntry{name: "distribution/lib/hard", kind: tar.TypeLink, target: "distribution/lib/data"}},
		{"symlink escape", runtimeTarEntry{name: "distribution/lib/escape", kind: tar.TypeSymlink, target: "../../outside"}},
		{"dangling link", runtimeTarEntry{name: "distribution/lib/dangling", kind: tar.TypeSymlink, target: "unknown"}},
		{"privileged mode", runtimeTarEntry{name: "distribution/lib/setuid", kind: tar.TypeReg, mode: 04755}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			plan := writeRuntimeProfile(t, p, profile, append(files, tt.entry))
			if _, err := InstallProjectRuntime(t.Context(), profile, plan.PlanSHA256); err == nil {
				t.Fatal("invalid archive was installed")
			}
		})
	}
	nodes, err := os.ReadDir(p.Root)
	if err != nil || len(nodes) != 0 {
		t.Fatalf("failed install left state behind: %v %v", nodes, err)
	}
}

func TestProjectRuntimeAuthorizationAndReadback(t *testing.T) {
	p, profile, files := runtimeInstallFixture(t)
	plan := writeRuntimeProfile(t, p, profile, files)
	denied := errors.New("approval revoked")
	target := filepath.Join(p.Root, p.Kind, p.Version)
	orphan := filepath.Join(p.Root, p.stageName())
	if err := os.Mkdir(orphan, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "unfinished"), []byte("partial archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, dispatched, err := ExecuteProjectRuntimeInstall(t.Context(), profile, plan.PlanSHA256, true, func(context.Context) error {
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("version was visible before authorization: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(orphan, "unfinished")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("previous staging data still exists: %v", err)
		}
		return denied
	}); dispatched || !errors.Is(err, denied) {
		t.Fatalf("denied install reported %t %v", dispatched, err)
	}
	if nodes, err := os.ReadDir(p.Root); err != nil || len(nodes) != 0 {
		t.Fatalf("denied install left state behind: %v %v", nodes, err)
	}
	installed, err := InstallProjectRuntime(t.Context(), profile, plan.PlanSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.Archive); err != nil {
		t.Fatal(err)
	}
	observed, dispatched, err := ExecuteProjectRuntimeInstall(t.Context(), profile, plan.PlanSHA256, false,
		func(context.Context) error { t.Error("readback tried to authorize publication"); return denied })
	if err != nil || dispatched || observed != installed {
		t.Fatalf("readback differs: %+v %t %v", observed, dispatched, err)
	}
}

func TestLiveProjectReleaseWithInstalledRuntime(t *testing.T) {
	old, newer := os.Getenv("CMP_TEST_PROJECT_RUNTIME_OLD"), os.Getenv("CMP_TEST_PROJECT_RUNTIME_NEW")
	if old == "" || newer == "" {
		t.Skip("requires two installed Node.js receipts and a disposable systemd host")
	}
	dir, err := os.MkdirTemp("/opt", "runtime-release-")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(dir)
	unit := "plumego-site-" + name + ".service"
	unitPath := filepath.Join(systemUnitDirectory, unit)
	t.Cleanup(func() {
		if _, err := os.Stat(unitPath); err == nil {
			if err := exec.Command("/usr/bin/systemctl", "stop", "--", unit).Run(); err != nil {
				t.Error(err)
			}
			if err := os.Remove(unitPath); err != nil {
				t.Error(err)
			}
			if err := exec.Command("/usr/bin/systemctl", "daemon-reload").Run(); err != nil {
				t.Error(err)
			}
		} else if !os.IsNotExist(err) {
			t.Error(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	journal, data, work := filepath.Join(dir, "journal"), filepath.Join(dir, "data"), filepath.Join(dir, "work")
	for _, location := range []string{journal, data} {
		if err := os.Mkdir(location, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(work, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(work, 0755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/readyz", port)
	app := filepath.Join(work, "server.js")
	body := []byte(fmt.Sprintf("require('node:http').createServer((_, res) => res.end(process.version)).listen(%d, '127.0.0.1')\n", port))
	if err := os.WriteFile(app, body, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(app, 0644); err != nil {
		t.Fatal(err)
	}
	profiles := make(map[string]string, 2)
	for _, receiptPath := range []string{old, newer} {
		var receipt ProjectRuntimeInstallReceipt
		if err := DecodeFile(receiptPath, &receipt); err != nil || receipt.Kind != "nodejs" || !versionPattern.MatchString(receipt.Version) {
			t.Fatalf("invalid installed runtime receipt: %v", err)
		}
		projectPath := filepath.Join(dir, receipt.Version+"-project.json")
		fixtureJSON(t, projectPath, NativeProject{Name: name, Version: receipt.Version, Kind: "nodejs", User: "daemon",
			Artifact: app, ArtifactSHA: sum(body), Runtime: receipt.Binary, RuntimeSHA: receipt.RuntimeSHA256,
			Work: work, Data: data, MemoryMiB: 128, CPUMilli: 250})
		profile := filepath.Join(dir, receipt.Version+"-release.json")
		fixtureJSON(t, profile, ProjectReleaseProfile{Name: name, Version: receipt.Version, HostSHA256: receipt.HostSHA256,
			ProjectProfile: projectPath, Systemctl: "/usr/bin/systemctl", SystemdAnalyze: "/usr/bin/systemd-analyze", Journal: journal,
			ReadinessURL: url})
		profiles[receiptPath] = profile
	}
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	for _, step := range []struct{ receipt, action string }{{old, "deploy"}, {newer, "deploy"}, {old, "rollback"}} {
		profile := profiles[step.receipt]
		plan, err := PlanProjectRelease(t.Context(), profile, step.action)
		if err != nil {
			t.Fatal(err)
		}
		state, written := ExecuteProjectRelease(t.Context(), profile, plan.Version+"-"+step.action, plan, true,
			func(context.Context) error { return nil })
		if !written || state != "running" {
			t.Fatalf("%s %s: state=%q dispatched=%t", step.action, plan.Version, state, written)
		}
		response, err := client.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		version, err := io.ReadAll(io.LimitReader(response.Body, 64))
		if err := errors.Join(err, response.Body.Close()); err != nil || string(version) != "v"+plan.Version {
			t.Fatalf("wrong runtime after %s: %q %v", step.action, version, err)
		}
		t.Logf("%s %s returned %s at the readiness endpoint", step.action, plan.Version, version)
	}
}

func runtimeInstallFixture(t *testing.T) (ProjectRuntimeInstallProfile, string, []runtimeTarEntry) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("requires disposable Linux root environment")
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store := filepath.Join(dir, "runtimes")
	if err := os.Mkdir(store, 0755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	p := ProjectRuntimeInstallProfile{
		Root: store, Archive: filepath.Join(dir, "bundle.tar.gz"), Prefix: "distribution", Binary: "bin/node",
		Kind: "nodejs", Version: "1.0.0", Arch: runtime.GOARCH, HostSHA256: host,
	}
	return p, filepath.Join(dir, "profile.json"), []runtimeTarEntry{
		{name: "distribution/bin/node", kind: tar.TypeReg, mode: 0755, data: executable},
		{name: "distribution/lib/data", kind: tar.TypeReg, mode: 0644, data: []byte("dependency")},
		{name: "distribution/bin/alias", kind: tar.TypeSymlink, target: "../lib/data"},
	}
}

func writeRuntimeProfile(t *testing.T, p ProjectRuntimeInstallProfile, profile string, files []runtimeTarEntry) ProjectRuntimeInstallPlan {
	t.Helper()
	data := runtimeTestArchive(t, files)
	if err := os.WriteFile(p.Archive, data, 0600); err != nil {
		t.Fatal(err)
	}
	p.ArchiveSHA = sum(data)
	settings, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, settings, 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanProjectRuntimeInstall(t.Context(), profile)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func runtimeTestArchive(t *testing.T, files []runtimeTarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzipWriter := gzip.NewWriter(&buf)
	archive := tar.NewWriter(gzipWriter)
	for _, file := range files {
		h := &tar.Header{Name: file.name, Typeflag: file.kind, Mode: file.mode, Size: int64(len(file.data)), Linkname: file.target}
		if err := archive.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(file.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
