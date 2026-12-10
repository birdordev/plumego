package delivery

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
	for _, version := range []string{"v1", "v2", "unhealthy"} {
		folder := filepath.Join(dir, version)
		if err := os.Mkdir(folder, 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(folder, "server")
		body := []byte("#!/bin/sh\nexec /usr/bin/sleep 90\n")
		if version == "unhealthy" {
			body = []byte("#!/bin/sh\nexit 1\n")
		}
		if err := os.WriteFile(path, body, 0755); err != nil {
			t.Fatal(err)
		}
		project := filepath.Join(dir, version+"-project.json")
		fixtureJSON(t, project, NativeProject{Name: name, Version: version, Kind: "generic", User: daemon,
			Artifact: path, ArtifactSHA: sum(body), Work: folder, Data: data, MemoryMiB: 32, CPUMilli: 200})
		profiles[version] = filepath.Join(dir, version+".json")
		fixtureJSON(t, profiles[version], ProjectReleaseProfile{Name: name, Version: version, HostSHA256: host,
			ProjectProfile: project, Systemctl: "/usr/bin/systemctl", SystemdAnalyze: "/usr/bin/systemd-analyze", Journal: journal})
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, step := range []struct{ version, action, state, current string }{
		{"v1", "deploy", "running", "v1"},
		{"v2", "deploy", "running", "v2"},
		{"unhealthy", "deploy", "rolled_back", "v2"},
		{"v1", "rollback", "running", "v1"},
	} {
		intent, err := PlanProjectRelease(ctx, profiles[step.version], step.action)
		if err != nil {
			t.Fatalf("plan %s %s: %v", step.action, step.version, err)
		}
		id := step.version + "-" + step.action
		deny := func(context.Context) error { return errors.New("approval missing") }
		if state, written := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, true, deny); state != "" || written {
			t.Fatalf("denied release dispatched: %q %t", state, written)
		}
		if state, written := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, true, func(context.Context) error { return nil }); state != step.state || !written {
			t.Fatalf("%s %s got state=%q dispatch=%t", step.action, step.version, state, written)
		}
		if state, written := ExecuteProjectRelease(ctx, profiles[step.version], id, intent, false, nil); state != step.state || written {
			t.Fatalf("reconcile %s got state=%q dispatch=%t", step.version, state, written)
		}
		if raw, err := os.ReadFile(target); err != nil || !strings.Contains(string(raw), "("+step.current+")") {
			t.Fatalf("wrong installed release after %s: %v", step.version, err)
		}
	}
}
