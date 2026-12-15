package localruntime

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeProjectServiceControl(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_PROJECT_SERVICE") != "1" {
		t.Skip("requires a disposable systemd host")
	}
	cfg, project, endpoint := makeProjectWebFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil || len(targets) != 3*len(projectReleaseActions()) {
		t.Fatalf("catalog: %d targets, error=%v", len(targets), err)
	}
	preview := func(version, action string) (*OperationPlan, error) {
		target := projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: project, Version: version}, Action: action}
		return prepareProjectReleasePreflight(ctx, paths[target.key()], targets[target.key()], delivery.ProjectResourceLimits{})
	}
	prepare := func(id, version, action string) Operation {
		t.Helper()
		plan, err := preview(version, action)
		if err != nil || !plan.valid() {
			t.Fatalf("preflight %s %s: %+v %v", action, version, plan, err)
		}
		return Operation{OperationInput: OperationInput{ID: id, Plan: *plan}}
	}
	ineligible := func(version, action string) {
		t.Helper()
		if plan, err := preview(version, action); plan != nil || !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ineligible %s %s: %+v %v", action, version, plan, err)
		}
	}
	gates := 0
	allow := func(context.Context) error { gates++; return nil }
	deny := errors.New("authorization revoked")
	checkHTTP := func(want string) {
		t.Helper()
		if want != "" {
			assertProjectWebBody(t, endpoint, want)
			return
		}
		address, err := url.Parse(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := net.DialTimeout("tcp", address.Host, time.Second)
		if err == nil {
			closeErr := conn.Close()
			t.Fatalf("stopped service is still listening: %v", closeErr)
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("stopped service did not refuse connections: %v", err)
		}
	}
	unit := "plumego-site-" + project + ".service"
	independent := func(action string) {
		t.Helper()
		if err := exec.CommandContext(ctx, "/usr/bin/systemctl", action, "--", unit).Run(); err != nil {
			t.Fatal(err)
		}
	}
	ineligible("v1", "start")
	initial := prepare("control-deploy", "v1", "deploy")
	assertProjectWebOperation(t, ctx, cfg, initial, true, allow, "running", false)
	checkHTTP("v1")
	ineligible("v2", "stop")
	ineligible("v1", "start")
	stop := prepare("control-stop", "v1", "stop")
	if state, ran, err := projectReleaseOperation(ctx, cfg, stop, true, func(context.Context) error { return deny }); state != "" || ran || !errors.Is(err, deny) {
		t.Fatalf("revoked stop: %q %t %v", state, ran, err)
	}
	checkHTTP("v1")
	assertProjectWebOperation(t, ctx, cfg, stop, true, allow, "stopped", false)
	checkHTTP("")
	assertProjectWebOperation(t, ctx, cfg, stop, false, nil, "stopped", false)
	if state, ran, err := projectReleaseOperation(ctx, cfg, stop, true, allow); state != "stopped" || ran || err != nil || gates != 2 {
		t.Fatalf("retry issued another stop: %q %t %d %v", state, ran, gates, err)
	}
	ineligible("v1", "stop")
	ineligible("v1", "restart")
	independent("start")
	assertProjectWebOperation(t, ctx, cfg, stop, false, nil, "", true)
	independent("stop")
	checkHTTP("")
	start := prepare("control-start", "v1", "start")
	assertProjectWebOperation(t, ctx, cfg, start, true, allow, "running", false)
	checkHTTP("v1")
	stale := prepare("control-stale", "v1", "stop")
	restart := prepare("control-restart", "v1", "restart")
	assertProjectWebOperation(t, ctx, cfg, restart, true, allow, "running", false)
	checkHTTP("v1")
	withdrawn := cfg
	withdrawn.ProjectReleaseConsole = false
	assertProjectWebOperation(t, ctx, withdrawn, restart, false, nil, "running", false)
	assertProjectWebOperation(t, ctx, cfg, start, false, nil, "", true)
	assertProjectWebOperation(t, ctx, cfg, stale, true, allow, "", true)
	if gates != 4 {
		t.Fatalf("unexpected authorization calls: %d", gates)
	}
	checkHTTP("v1")
	var profile delivery.ProjectReleaseProfile
	if err := delivery.DecodeFile(cfg.ProjectReleases[0], &profile); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(profile.Journal, restart.ID+".control.json.done")); err != nil {
		t.Fatal(err)
	}
	assertProjectWebOperation(t, ctx, cfg, restart, true, allow, "", true)
	if gates != 4 {
		t.Fatal("restart without a persisted receipt was dispatched again")
	}
	upgrade := prepare("control-upgrade", "v2", "deploy")
	assertProjectWebOperation(t, ctx, cfg, upgrade, true, allow, "running", false)
	rollback := prepare("control-rollback", "v1", "rollback")
	enable, disable := testProjectStartupControl(t, ctx, cfg, project, endpoint, prepare, ineligible)
	if file := os.Getenv("CMP_TEST_PROJECT_WEB_PLANS"); file != "" {
		writeProjectWebJSON(t, file, map[string]OperationPlan{
			"deploy": initial.Plan, "upgrade": upgrade.Plan, "rollback": rollback.Plan,
			"start": start.Plan, "stop": stop.Plan, "restart": restart.Plan, enable.Plan.Action: enable.Plan, disable.Plan.Action: disable.Plan,
		})
	}
}

func testProjectStartupControl(t *testing.T, ctx context.Context, cfg collectorConfig, project, endpoint string,
	prepare func(string, string, string) Operation, ineligible func(string, string),
) (Operation, Operation) {
	t.Helper()
	checkObserved := func(mode, state string) {
		t.Helper()
		observed, err := delivery.InspectProjectDeployments(ctx, cfg.ProjectReleases)
		if err != nil || len(observed) != 1 || observed[0].Name != project || observed[0].State != state || observed[0].Startup != mode {
			t.Fatalf("startup observation: %+v %v", observed, err)
		}
	}
	allow := func(context.Context) error { return nil }
	checkObserved("disabled", "running")
	ineligible("v1", delivery.ServiceEnableAtBoot)
	ineligible("v2", delivery.ServiceDisableAtBoot)
	enable := prepare("control-enable", "v2", delivery.ServiceEnableAtBoot)
	denied := errors.New("startup approval revoked")
	state, ran, err := projectReleaseOperation(ctx, cfg, enable, true, func(context.Context) error { return denied })
	if state != "" || ran || !errors.Is(err, denied) {
		t.Fatalf("revoked startup action: %q %t %v", state, ran, err)
	}
	checkObserved("disabled", "running")
	// A second dispatch of the same preflight after the mode changes is stale.
	stale := enable
	stale.ID = "control-enable-stale"
	assertProjectWebOperation(t, ctx, cfg, enable, true, allow, delivery.ServiceBootEnabled, false)
	checkObserved("enabled", "running")
	assertProjectWebBody(t, endpoint, "v2")
	assertProjectWebOperation(t, ctx, cfg, enable, false, nil, delivery.ServiceBootEnabled, false)
	assertProjectWebOperation(t, ctx, cfg, stale, true, allow, "", true)
	ineligible("v2", delivery.ServiceEnableAtBoot)
	stop := prepare("control-boot-stop", "v2", "stop")
	assertProjectWebOperation(t, ctx, cfg, stop, true, allow, "stopped", false)
	checkObserved("enabled", "stopped")
	disable := prepare("control-disable", "v2", delivery.ServiceDisableAtBoot)
	assertProjectWebOperation(t, ctx, cfg, disable, true, allow, delivery.ServiceBootDisabled, false)
	checkObserved("disabled", "stopped")
	assertProjectWebOperation(t, ctx, cfg, disable, false, nil, delivery.ServiceBootDisabled, false)
	assertProjectWebOperation(t, ctx, cfg, enable, false, nil, "", true)
	var profile delivery.ProjectReleaseProfile
	if err := delivery.DecodeFile(cfg.ProjectReleases[1], &profile); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(profile.Journal, disable.ID+".control.json.done")); err != nil {
		t.Fatal(err)
	}
	assertProjectWebOperation(t, ctx, cfg, disable, true, allow, "", true)
	checkObserved("disabled", "stopped")
	return enable, disable
}
