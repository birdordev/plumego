package delivery

import (
	"context"
	"encoding/json"
	"errors"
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
		if err := errors.Join(task("stop", unit), os.Remove(fragment), task("daemon-reload")); err != nil {
			t.Error(err)
		}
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
		state, actions, err := PreviewService(ctx, profile)
		if err != nil || state.Unit != unit || state.Version != "v1" {
			t.Fatalf("preview %s: %+v %v", step.action, state, err)
		}
		var consolePlan ServiceIntent
		for _, intent := range actions {
			if intent.Action == step.action {
				consolePlan = intent
			}
		}
		if consolePlan.SHA256 == "" || consolePlan.SHA256 == plan.SHA256 || consolePlan.BaselineSHA256 != plan.BaselineSHA256 {
			t.Fatalf("preview lost valid %s plan: %+v", step.action, actions)
		}
		if state, written, err := ExecuteService(ctx, profile, consolePlan, false, true, authorize); state != "" || written || err == nil {
			t.Fatalf("console plan accepted through CLI path: %s", step.action)
		}
		if state, written, err := ExecuteService(ctx, profile, consolePlan, true, true, nil); state != "" || written || err == nil {
			t.Fatalf("unauthorized action %s", step.action)
		}
		if state, written, err := ExecuteService(ctx, profile, consolePlan, true, true, authorize); state != step.state || !written || err != nil {
			t.Fatalf("execute %s: state=%q dispatched=%t err=%v", step.action, state, written, err)
		}
		if state, written, err := ExecuteService(ctx, profile, consolePlan, true, false, nil); state != step.state || written || err != nil {
			t.Fatalf("reconcile %s: state=%q dispatched=%t err=%v", step.action, state, written, err)
		}
		if state, written, err := ExecuteService(ctx, profile, consolePlan, true, true, authorize); state != "" || written || err == nil {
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
