package localruntime

import (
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
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeProjectWebRelease(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_PROJECT_WEB_RELEASE") != "1" {
		t.Skip("requires a disposable systemd host")
	}
	cfg, project, endpoint := makeProjectWebFixture(t)
	for _, path := range cfg.ProjectReleases {
		var profile delivery.ProjectReleaseProfile
		if err := delivery.DecodeFile(path, &profile); err != nil {
			t.Fatal(err)
		}
		profile.VersionedReadiness = true
		writeProjectWebJSON(t, path, profile)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil || len(targets) != 3*len(projectReleaseActions()) {
		t.Fatalf("catalog: %d targets, error=%v", len(targets), err)
	}
	prepare := func(version, action string) OperationPlan {
		t.Helper()
		target := projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: project, Version: version}, Action: action}
		plan, err := prepareProjectReleasePreflight(ctx, paths[target.key()], targets[target.key()], delivery.ProjectResourceLimits{})
		if err != nil || !plan.valid() {
			t.Fatalf("preflight %s %s: %+v %v", action, version, plan, err)
		}
		var manifest projectReleaseManifest
		if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil || !manifest.Target.VersionedReadiness {
			t.Fatalf("preflight did not expose versioned readiness: %v", err)
		}
		return *plan
	}
	deny := errors.New("authorization revoked")
	allow := func(context.Context) error { return nil }
	checkIneligible := func(action string) {
		t.Helper()
		target := projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: project, Version: "v1"}, Action: action}
		if plan, err := prepareProjectReleasePreflight(ctx, paths[target.key()], targets[target.key()], delivery.ProjectResourceLimits{}); plan != nil || !errors.Is(err, ErrConflict) {
			t.Fatalf("expected an ineligible %s: %+v %v", action, plan, err)
		}
	}
	checkIneligible("rollback")
	first := prepare("v1", "deploy")
	initial := Operation{OperationInput: OperationInput{ID: "web-initial", Plan: first}}
	if state, ran, err := projectReleaseOperation(ctx, cfg, initial, true, func(context.Context) error { return deny }); state != "" || ran || !errors.Is(err, deny) {
		t.Fatalf("revoked initial release: %q %t %v", state, ran, err)
	}
	assertProjectWebOperation(t, ctx, cfg, initial, true, allow, "running", false)
	assertProjectWebBody(t, endpoint, "v1")
	checkIneligible("deploy")
	withdrawn := cfg
	withdrawn.ProjectReleaseConsole = false
	assertProjectWebOperation(t, ctx, withdrawn, initial, false, nil, "running", false)
	upgrade := prepare("v2", "deploy")
	upgraded := Operation{OperationInput: OperationInput{ID: "web-upgrade", Plan: upgrade}}
	assertProjectWebOperation(t, ctx, withdrawn, upgraded, true, allow, "", true)
	assertProjectWebBody(t, endpoint, "v1")
	assertProjectWebOperation(t, ctx, cfg, upgraded, true, allow, "running", false)
	assertProjectWebBody(t, endpoint, "v2")
	assertProjectWebOperation(t, ctx, cfg, upgraded, false, nil, "running", false)
	staleRollback := prepare("v1", "rollback")
	stale := Operation{OperationInput: OperationInput{ID: "web-stale-rollback", Plan: staleRollback}}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", "--", "plumego-site-"+project+".service").Run(); err != nil {
		t.Fatal(err)
	}
	assertProjectWebOperation(t, ctx, cfg, upgraded, false, nil, "", true)
	assertProjectWebOperation(t, ctx, cfg, stale, true, allow, "", true)
	assertProjectWebBody(t, endpoint, "v2")
	unhealthy := Operation{OperationInput: OperationInput{ID: "web-unhealthy", Plan: prepare("unhealthy", "deploy")}}
	assertProjectWebOperation(t, ctx, cfg, unhealthy, true, allow, "rolled_back", true)
	assertProjectWebOperation(t, ctx, cfg, unhealthy, false, nil, "rolled_back", false)
	assertProjectWebBody(t, endpoint, "v2")
	rollback := prepare("v1", "rollback")
	previous := Operation{OperationInput: OperationInput{ID: "web-rollback", Plan: rollback}}
	assertProjectWebOperation(t, ctx, cfg, previous, true, allow, "running", false)
	assertProjectWebBody(t, endpoint, "v1")
	assertProjectWebOperation(t, ctx, withdrawn, previous, false, nil, "running", false)
	if file := os.Getenv("CMP_TEST_PROJECT_WEB_PLANS"); file != "" {
		writeProjectWebJSON(t, file, map[string]OperationPlan{"deploy": first, "upgrade": upgrade, "rollback": rollback})
	}
}

func makeProjectWebFixture(t *testing.T) (collectorConfig, string, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/opt", "plumego-web-project-")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(dir)
	unit := "plumego-site-" + name + ".service"
	target := filepath.Join("/etc/systemd/system", unit)
	t.Cleanup(func() {
		if _, err := os.Lstat(target); err == nil {
			if err := exec.Command("/usr/bin/systemctl", "stop", "--", unit).Run(); err != nil {
				t.Error(err)
			}
			if err := exec.Command("/usr/bin/systemctl", "disable", "--", unit).Run(); err != nil {
				t.Error(err)
			}
			if err := os.Remove(target); err != nil {
				t.Error(err)
			}
			if err := exec.Command("/usr/bin/systemctl", "daemon-reload").Run(); err != nil {
				t.Error(err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	if err := errors.Join(err, listener.Close()); err != nil {
		t.Fatal(err)
	}
	host, err := delivery.ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, journal := filepath.Join(dir, "data"), filepath.Join(dir, "journal")
	for _, folder := range []string{data, journal} {
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
	}
	endpoint := "http://" + addr + "/" + name
	cfg := collectorConfig{ProjectReleaseConsole: true, OperationWorkers: 1}
	for _, version := range []string{"v1", "v2", "unhealthy"} {
		folder := filepath.Join(dir, version)
		if err := os.Mkdir(folder, 0755); err != nil {
			t.Fatal(err)
		}
		status := "200"
		if version == "unhealthy" {
			status = "503"
		}
		artifact := filepath.Join(folder, "server")
		source := filepath.Join(t.TempDir(), "main.go")
		code := fmt.Sprintf(`package main
import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)
func main() {
	if data := os.Getenv("PLUMEGO_PROJECT_DATA"); data != "" {
		if err := os.WriteFile(filepath.Join(data, "version"), []byte(%q), 0600); err != nil {
			panic(err)
		}
	}
	fmt.Println("<3>connection refused native-project-fixture")
	err := http.ListenAndServe(%q, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Host, "recovered.example.test") {
			if _, err := os.Stat(%q); err == nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		if r.URL.Path == %q {
			data := os.Getenv("PLUMEGO_PROJECT_DATA")
			body, err := os.ReadFile(filepath.Join(data, ".application-state"))
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if _, err := w.Write(body); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
			return
		}
		if r.URL.Path != %q {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Plumego-Project-Version", %q)
		w.WriteHeader(%s)
		if _, err := io.WriteString(w, %q); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}))
	panic(err)
}
`, version, "127.0.0.1:"+port, filepath.Join(folder, ".gateway-failure"), "/"+name+"/state", "/"+name, version, status, version)
		if err := os.WriteFile(source, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", artifact, source).CombinedOutput(); err != nil {
			t.Fatalf("build service fixture: %v\n%s", err, out)
		}
		body, err := os.ReadFile(artifact)
		if err != nil {
			t.Fatal(err)
		}
		project := filepath.Join(dir, version+"-project.json")
		writeProjectWebJSON(t, project, delivery.NativeProject{Name: name, Version: version, Kind: "generic", User: "daemon",
			Artifact: artifact, ArtifactSHA: digest(body), Work: folder, Data: data, MemoryMiB: 64, CPUMilli: 300})
		profile := filepath.Join(dir, version+"-release.json")
		writeProjectWebJSON(t, profile, delivery.ProjectReleaseProfile{Name: name, Version: version, HostSHA256: host, ProjectProfile: project,
			Systemctl: "/usr/bin/systemctl", SystemdAnalyze: "/usr/bin/systemd-analyze", Journal: journal, ReadinessURL: endpoint})
		cfg.ProjectReleases = append(cfg.ProjectReleases, profile)
	}
	return cfg, name, endpoint
}

func writeProjectWebJSON(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertProjectWebOperation(t *testing.T, ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate, want string, failed bool) {
	t.Helper()
	state, ran, err := projectReleaseOperation(ctx, cfg, op, execute, gate)
	if state != want || ran != (execute && want != "") || (err != nil) != failed {
		t.Fatalf("%s: got %q %t %v, expected %q, failure=%t", op.ID, state, ran, err, want, failed)
	}
}

func assertProjectWebBody(t *testing.T, endpoint, version string) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	res, err := client.Get(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(io.LimitReader(res.Body, 64))
	if err := errors.Join(readErr, res.Body.Close()); err != nil || res.StatusCode != http.StatusOK || string(body) != version {
		t.Fatalf("ready endpoint returned status=%d body=%q error=%v, want=%s", res.StatusCode, body, err, version)
	}
}
