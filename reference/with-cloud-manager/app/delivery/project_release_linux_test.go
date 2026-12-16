package delivery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectReleaseReadinessOnlyAllowsLoopbackWithoutRedirects(t *testing.T) {
	for _, endpoint := range []string{"http://localhost:8090/readyz", "http://192.0.2.1:8090/readyz",
		"http://127.0.0.1/readyz", "http://127.0.0.1:0/readyz", "https://127.0.0.1:8090/readyz",
		"http://user@127.0.0.1:8090/readyz", "http://127.0.0.1:8090/readyz?secret=key", "http://127.0.0.1:8090/readyz#fragment"} {
		if validProjectReadinessURL(endpoint) {
			t.Errorf("unexpectedly valid endpoint %q", endpoint)
		}
	}
	if !validProjectReadinessURL("http://[::1]:8090/readyz") || !validProjectReadinessURL("http://127.0.0.1:8090/readyz") {
		t.Fatal("valid loopback endpoint rejected")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/readyz", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	if awaitProjectReadiness(t.Context(), server.URL+"/redirect", 200*time.Millisecond) {
		t.Fatal("redirect satisfied readiness")
	}
	if !awaitProjectReadiness(t.Context(), server.URL+"/readyz", time.Second) {
		t.Fatal("healthy service failed readiness")
	}
}

func TestVersionedProjectReadiness(t *testing.T) {
	for _, tc := range []struct {
		name     string
		versions []string
		ready    bool
	}{
		{name: "matching", versions: []string{"v2"}, ready: true},
		{name: "missing"},
		{name: "previous version", versions: []string{"v1"}},
		{name: "duplicate", versions: []string{"v2", "v2"}},
		{name: "ambiguous", versions: []string{"v2, v1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for _, version := range tc.versions {
					w.Header().Add(projectReadinessVersionHeader, version)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			if ready := awaitHTTPReadiness(t.Context(), server.URL+"/readyz", "v2", 200*time.Millisecond); ready != tc.ready {
				t.Fatalf("versioned readiness = %t, want %t", ready, tc.ready)
			}
		})
	}
}

func TestLiveNativeProjectRelease(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_PROJECT_RELEASE") != "1" {
		t.Skip("requires an authorized disposable Linux service name")
	}
	dir, err := os.MkdirTemp("/opt", "plumego-release-test-")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(dir)
	unit := "plumego-site-" + name + ".service"
	target := filepath.Join(systemUnitDirectory, unit)
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/systemctl", "stop", "--", unit).Run()
		_ = os.Remove(target)
		_ = exec.Command("/usr/bin/systemctl", "daemon-reload").Run()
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
	if closeErr := listener.Close(); err != nil || closeErr != nil {
		t.Fatal(errors.Join(err, closeErr))
	}
	readinessPath := "/" + name
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	const daemon = "daemon"
	journal := filepath.Join(dir, "journal")
	data := filepath.Join(dir, "data")
	for _, path := range []string{journal, data} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	profiles := map[string]string{}
	for _, version := range []string{"v1", "v2", "unhealthy", "broken", "wrong-version"} {
		folder := filepath.Join(dir, version)
		if err := os.Mkdir(folder, 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(folder, "server")
		status := "204"
		responseVersion := version
		if version == "wrong-version" {
			responseVersion = "v1"
		}
		if version == "unhealthy" {
			status = "503"
		}
		if version == "broken" {
			if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
				t.Fatal(err)
			}
		} else {
			source := filepath.Join(t.TempDir(), "main.go")
			code := fmt.Sprintf(`package main
import "net/http"
func main() {
	err := http.ListenAndServe(%q, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != %q {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set(%q, %q)
		w.WriteHeader(%s)
	}))
	panic(err)
}
`, "127.0.0.1:"+port, readinessPath, projectReadinessVersionHeader, responseVersion, status)
			if err := os.WriteFile(source, []byte(code), 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", path, source).CombinedOutput(); err != nil {
				t.Fatalf("build service fixture: %v\n%s", err, out)
			}
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		project := filepath.Join(dir, version+"-project.json")
		fixtureJSON(t, project, NativeProject{Name: name, Version: version, Kind: "generic", User: daemon,
			Artifact: path, ArtifactSHA: sum(body), Work: folder, Data: data, MemoryMiB: 32, CPUMilli: 200})
		profiles[version] = filepath.Join(dir, version+".json")
		fixtureJSON(t, profiles[version], ProjectReleaseProfile{Name: name, Version: version, HostSHA256: host,
			ProjectProfile: project, Systemctl: "/usr/bin/systemctl", SystemdAnalyze: "/usr/bin/systemd-analyze", Journal: journal,
			ReadinessURL: "http://" + addr + readinessPath, VersionedReadiness: true})
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	paths := []string{profiles["v2"], profiles["v1"], profiles["unhealthy"], profiles["broken"], profiles["wrong-version"]}
	checkObservation := func(state, version string) {
		t.Helper()
		items, err := InspectProjectDeployments(ctx, paths)
		if err != nil || len(items) != 1 {
			t.Fatalf("inspect project: %+v %v", items, err)
		}
		item := items[0]
		if !item.Valid() || item.Name != name || item.State != state || item.CurrentVersion != version ||
			len(item.Versions) != len(paths) || item.Versions[0].Version != "broken" || item.Versions[1].Version != "unhealthy" {
			t.Fatalf("wrong project observation, expected %s %s, got %+v", state, version, item)
		}
		t.Logf("observed %s %s", state, version)
	}
	checkObservation("undeployed", "")
	if _, err := InspectProjectDeployments(ctx, []string{profiles["v1"], profiles["v1"]}); err == nil {
		t.Fatal("ambiguous project versions were accepted")
	}
	for _, step := range []struct{ version, action, state, current string }{
		{"v1", "deploy", "running", "v1"},
		{"v2", "deploy", "running", "v2"},
		{"unhealthy", "deploy", "rolled_back", "v2"},
		{"wrong-version", "deploy", "rolled_back", "v2"},
		{"broken", "deploy", "rolled_back", "v2"},
		{"v1", "rollback", "running", "v1"},
	} {
		intent, err := PlanProjectRelease(ctx, profiles[step.version], step.action)
		if err != nil {
			t.Fatalf("plan %s %s: %v", step.action, step.version, err)
		}
		id := step.version + "-" + step.action
		deny := func(context.Context) error { return errors.New("approval missing") }
		if state, written, err := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, true, deny); state != "" || written || err == nil {
			t.Fatalf("denied release: %q %t %v", state, written, err)
		}
		if state, written, err := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, true, func(context.Context) error { return nil }); state != step.state || !written || (err != nil) != (step.state == "rolled_back") {
			t.Fatalf("%s %s got state=%q dispatch=%t error=%v", step.action, step.version, state, written, err)
		}
		if state, written, err := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, false, nil); state != step.state || written || err != nil {
			t.Fatalf("reconcile %s got state=%q dispatch=%t error=%v", step.version, state, written, err)
		}
		if raw, err := os.ReadFile(target); err != nil || !strings.Contains(string(raw), "("+step.current+")") {
			t.Fatalf("wrong installed release after %s: %v", step.version, err)
		}
		if !awaitHTTPReadiness(ctx, "http://"+addr+readinessPath, step.current, time.Second) {
			t.Fatalf("active version no longer serves traffic after %s", step.version)
		}
		checkObservation("running", step.current)
		if step.version == "v2" {
			if err := os.Remove(filepath.Join(journal, id+".json.ready")); err != nil {
				t.Fatal(err)
			}
			if state, written, err := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, false, nil); state != "" || written || !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("reconcile without a persisted readiness receipt: %q %t %v", state, written, err)
			}
		}
	}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "stop", "--", unit).Run(); err != nil {
		t.Fatal(err)
	}
	checkObservation("stopped", "v1")
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(strings.Replace(string(raw), "RestartSec=2s", "RestartSec=3s", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	checkObservation("unknown", "")
}
