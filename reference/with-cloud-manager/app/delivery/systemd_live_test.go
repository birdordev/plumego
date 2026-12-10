package delivery

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveManagedSiteService(t *testing.T) {
	if os.Getenv("CMP_TEST_DELIVERY_SYSTEMD") != "1" {
		t.Skip("requires a disposable Linux systemd host")
	}
	const unit = "plumego-site-delivery-fixture.service"
	const systemctl = "/usr/bin/systemctl"
	fragment := filepath.Join("/etc/systemd/system", unit)
	file, err := os.OpenFile(fragment, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	task := func(args ...string) error { return exec.Command(systemctl, args...).Run() }
	t.Cleanup(func() {
		_ = task("stop", unit)
		_ = os.Remove(fragment)
		_ = task("daemon-reload")
	})
	content := []byte("[Unit]\nDescription=Disposable application delivery fixture\n[Service]\nType=simple\nExecStart=/usr/bin/sleep infinity\n")
	if _, err := file.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := task("daemon-reload"); err != nil {
		t.Fatal(err)
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(ServiceProfile{Name: "delivery-fixture", Version: "v1", Unit: unit, Systemctl: systemctl,
		HostSHA256: host, FragmentSHA256: sum(content)})
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "service.json")
	writeGatewayFile(t, profile, data)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	authorize := func(context.Context) error { return nil }
	for _, step := range []struct{ action, state string }{{"start", "running"}, {"restart", "running"}, {"stop", "stopped"}} {
		plan, err := PlanService(ctx, profile, step.action)
		if err != nil {
			t.Fatalf("plan %s: %v", step.action, err)
		}
		if state, written := ExecuteService(ctx, profile, plan, true, nil); state != "" || written {
			t.Fatalf("unauthorized action %s", step.action)
		}
		if state, written := ExecuteService(ctx, profile, plan, true, authorize); state != step.state || !written {
			t.Fatalf("execute %s: state=%q dispatched=%t", step.action, state, written)
		}
		if state, written := ExecuteService(ctx, profile, plan, false, nil); state != step.state || written {
			t.Fatalf("reconcile %s: state=%q dispatched=%t", step.action, state, written)
		}
		if state, written := ExecuteService(ctx, profile, plan, true, authorize); state != "" || written {
			t.Fatalf("approved state was replayed: %s", step.action)
		}
	}
	if err := os.WriteFile(fragment, append(content, []byte("# drift\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanService(ctx, profile, "start"); err == nil {
		t.Fatal("modified unit was accepted")
	}
}
