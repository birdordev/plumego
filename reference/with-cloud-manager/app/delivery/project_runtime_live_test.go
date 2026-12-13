package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLiveProjectReleaseWithInstalledRuntime(t *testing.T) {
	old, newer := os.Getenv("CMP_TEST_PROJECT_RUNTIME_OLD"), os.Getenv("CMP_TEST_PROJECT_RUNTIME_NEW")
	if old == "" || newer == "" {
		t.Skip("requires two installed Node.js receipts and a disposable systemd host")
	}
	site := newRuntimeReleaseSite(t)
	app := writeRuntimeAppFile(t, site.work, "server.js",
		"require('node:http').createServer((_, res) => res.end(process.version)).listen(Number(process.argv[2]), '127.0.0.1')\n")
	releases := make([]runtimeReleaseCandidate, 0, 2)
	for _, receiptPath := range []string{old, newer} {
		var receipt ProjectRuntimeInstallReceipt
		if err := DecodeFile(receiptPath, &receipt); err != nil || receipt.Kind != "nodejs" || !receipt.Valid() {
			t.Fatalf("invalid installed runtime receipt: %v", err)
		}
		releases = append(releases, site.candidate(t, receipt, receipt.Version, app, "v"+receipt.Version))
	}
	site.verifyUpgradeAndRollback(t, releases[0], releases[1])
}

func TestLiveProjectRuntimeMatrix(t *testing.T) {
	manifest := os.Getenv("CMP_TEST_PROJECT_RUNTIME_MATRIX")
	if manifest == "" || runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("requires verified runtime archives and a disposable Linux systemd host")
	}
	var sources []ProjectRuntimeInstallProfile
	if err := DecodeFile(manifest, &sources); err != nil {
		t.Fatal(err)
	}
	matrix := make(map[string]ProjectRuntimeInstallProfile, len(sources))
	for _, source := range sources {
		if _, exists := matrix[source.Kind]; exists {
			t.Fatalf("duplicate runtime archive for %s", source.Kind)
		}
		matrix[source.Kind] = source
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"java", "php", "python", "dotnet"} {
		t.Run(kind, func(t *testing.T) {
			source, exists := matrix[kind]
			if !exists {
				t.Fatal("missing runtime archive")
			}
			site := newRuntimeReleaseSite(t)
			source.Root = filepath.Join(site.dir, "runtimes")
			source.Arch, source.HostSHA256 = runtime.GOARCH, host
			makeRuntimeFixtureDir(t, source.Root, 0755)
			profile := filepath.Join(site.dir, "runtime.json")
			fixtureJSON(t, profile, source)
			plan, err := PlanProjectRuntimeInstall(t.Context(), profile)
			if err != nil {
				t.Fatal(err)
			}
			installed, err := InstallProjectRuntime(t.Context(), profile, plan.PlanSHA256)
			if err != nil {
				t.Fatal(err)
			}
			if repeated, err := InstallProjectRuntime(t.Context(), profile, plan.PlanSHA256); err != nil || repeated != installed {
				t.Fatalf("idempotent installation: %v", err)
			}
			probe := filepath.Join(site.work, "probe")
			makeRuntimeBuildDir(t, probe)
			output := runRuntimeFixtureTool(t, probe, installed.Binary, "--version")
			t.Logf("installed %s %s, entry point reported %s", kind, source.Version, strings.SplitN(output, "\n", 2)[0])
			releases := make([]runtimeReleaseCandidate, 0, 2)
			for _, version := range []string{"v1", "v2"} {
				work := filepath.Join(site.work, version)
				makeRuntimeBuildDir(t, work)
				app := buildRuntimeFixtureApp(t, installed, work, version)
				releases = append(releases, site.candidate(t, installed, version, app, version))
			}
			site.verifyUpgradeAndRollback(t, releases[0], releases[1])
			observed, written, err := ExecuteProjectRuntimeInstall(t.Context(), profile, plan.PlanSHA256, false, nil)
			if err != nil || written || observed != installed {
				t.Fatalf("runtime changed after project release round trip: %t %v", written, err)
			}
		})
	}
}

type runtimeReleaseSite struct {
	dir, name, work, data, journal, url string
	port                                string
}

type runtimeReleaseCandidate struct {
	profile, version, want string
}

func newRuntimeReleaseSite(t *testing.T) runtimeReleaseSite {
	t.Helper()
	dir, err := os.MkdirTemp("/opt", "runtime-release-")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(dir)
	unit := "plumego-site-" + name + ".service"
	unitPath := filepath.Join(systemUnitDirectory, unit)
	t.Cleanup(func() {
		if _, err := os.Stat(unitPath); err == nil {
			stop := exec.Command("/usr/bin/systemctl", "stop", "--", unit).Run()
			remove := os.Remove(unitPath)
			reload := exec.Command("/usr/bin/systemctl", "daemon-reload").Run()
			if err := errors.Join(stop, remove, reload); err != nil {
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
	makeRuntimeFixtureDir(t, journal, 0700)
	makeRuntimeFixtureDir(t, data, 0700)
	makeRuntimeFixtureDir(t, work, 0755)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return runtimeReleaseSite{dir: dir, name: name, work: work, data: data, journal: journal, port: port,
		url: fmt.Sprintf("http://127.0.0.1:%s/readyz", port)}
}

func (site runtimeReleaseSite) candidate(t *testing.T, runtime ProjectRuntimeInstallReceipt, version, app, want string) runtimeReleaseCandidate {
	t.Helper()
	raw, err := os.ReadFile(app)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(site.dir, version+"-project.json")
	var environment string
	if runtime.Kind == "dotnet" {
		setRuntimeFixtureOwner(t, site.data)
		environment = filepath.Join(site.dir, version+".env")
		if err := os.WriteFile(environment, []byte("XDG_RUNTIME_DIR="+site.data+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixtureJSON(t, path, NativeProject{Name: site.name, Version: version, Kind: runtime.Kind, User: "daemon",
		Artifact: app, ArtifactSHA: sum(raw), Runtime: runtime.Binary, RuntimeSHA: runtime.RuntimeSHA256, Arguments: []string{site.port},
		Work: filepath.Dir(app), Data: site.data, Environment: environment, MemoryMiB: 192, CPUMilli: 500})
	release := filepath.Join(site.dir, version+"-release.json")
	fixtureJSON(t, release, ProjectReleaseProfile{Name: site.name, Version: version, HostSHA256: runtime.HostSHA256,
		ProjectProfile: path, Systemctl: "/usr/bin/systemctl", SystemdAnalyze: "/usr/bin/systemd-analyze", Journal: site.journal,
		ReadinessURL: site.url})
	return runtimeReleaseCandidate{profile: release, version: version, want: want}
}

func (site runtimeReleaseSite) verifyUpgradeAndRollback(t *testing.T, old, newer runtimeReleaseCandidate) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	for _, step := range []struct {
		release runtimeReleaseCandidate
		action  string
	}{{old, "deploy"}, {newer, "deploy"}, {old, "rollback"}} {
		plan, err := PlanProjectRelease(t.Context(), step.release.profile, step.action)
		if err != nil {
			t.Fatal(err)
		}
		state, written, err := ExecuteProjectRelease(t.Context(), step.release.profile, plan.Version+"-"+step.action, plan, true,
			func(context.Context) error { return nil })
		if !written || state != "running" || err != nil {
			t.Fatalf("%s %s: state=%q dispatched=%t error=%v", step.action, plan.Version, state, written, err)
		}
		response, err := client.Get(site.url)
		if err != nil {
			t.Fatal(err)
		}
		version, err := io.ReadAll(io.LimitReader(response.Body, 64))
		if err := errors.Join(err, response.Body.Close()); err != nil || string(version) != step.release.want {
			t.Fatalf("wrong release after %s: %q %v", step.action, version, err)
		}
		items, err := InspectProjectDeployments(t.Context(), []string{old.profile, newer.profile})
		if err != nil || len(items) != 1 || items[0].CurrentVersion != step.release.version || items[0].State != "running" {
			t.Fatalf("wrong site observation after %s: %+v %v", step.action, items, err)
		}
		t.Logf("%s %s returned %s at the readiness endpoint", step.action, plan.Version, version)
	}
}

func makeRuntimeFixtureDir(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(path, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}
