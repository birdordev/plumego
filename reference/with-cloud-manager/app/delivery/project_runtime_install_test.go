package delivery

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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

func TestAcceptanceRuntimeInstallPreservesConcurrentTarget(t *testing.T) {
	p, profile, files := runtimeInstallFixture(t)
	plan := writeRuntimeProfile(t, p, profile, files)
	parent := filepath.Join(p.Root, p.Kind)
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, p.Version)
	_, sent, err := ExecuteProjectRuntimeInstall(t.Context(), profile, plan.PlanSHA256, true, func(context.Context) error {
		return os.Mkdir(target, 0o700)
	})
	if sent || !errors.Is(err, ErrProjectRuntimeIneligible) {
		t.Fatalf("install with a concurrently created destination: sent=%t err=%v", sent, err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("existing directory was replaced: %v %v", info, err)
	}
	children, err := os.ReadDir(target)
	if err != nil || len(children) != 0 {
		t.Fatalf("concurrent target was modified: %v %v", children, err)
	}
}

func TestAcceptanceRuntimeInstallRechecksAfterAuthorization(t *testing.T) {
	p, profile, files := runtimeInstallFixture(t)
	plan := writeRuntimeProfile(t, p, profile, files)
	parent := filepath.Join(p.Root, p.Kind)
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	_, sent, err := ExecuteProjectRuntimeInstall(t.Context(), profile, plan.PlanSHA256, true, func(context.Context) error {
		if err := os.Rename(parent, parent+"-moved"); err != nil {
			return err
		}
		return os.Mkdir(parent, 0o755)
	})
	if sent || !errors.Is(err, ErrProjectRuntimeIneligible) {
		t.Fatalf("install into a replacement parent: sent=%t err=%v", sent, err)
	}
	if _, err := os.Stat(filepath.Join(parent, p.Version)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("version appeared in the replacement parent: %v", err)
	}
	receipt, err := InstallProjectRuntime(t.Context(), profile, plan.PlanSHA256)
	if err != nil {
		t.Fatal(err)
	}
	dependency := filepath.Join(filepath.Dir(receipt.Binary), "../lib/data")
	_, sent, err = ExecuteProjectRuntimeInstall(t.Context(), profile, plan.PlanSHA256, true, func(context.Context) error {
		return os.WriteFile(dependency, []byte("changed during authorization"), 0o644)
	})
	if sent || !errors.Is(err, ErrProjectRuntimeIneligible) {
		t.Fatalf("verification returned a stale receipt: sent=%t err=%v", sent, err)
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
