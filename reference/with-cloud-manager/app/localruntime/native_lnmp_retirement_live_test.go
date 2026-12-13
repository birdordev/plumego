package localruntime

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyNativeLNMPRetirement(t *testing.T, private, caddy string, site delivery.NativeLNMPProfile,
	release, stale delivery.NativeLNMPReleaseBundle, repository string, point delivery.SiteRecoveryReceipt,
) {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(private, "retire")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const retiring, kept = "native-retire.example.test", "native-kept.example.test"
	neighbor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, "neighbor"); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(neighbor.Close)
	neighborPort := neighbor.Listener.Addr().(*net.TCPAddr).Port
	bundle, err := delivery.PrepareCompose(delivery.Application{Name: "neighbor", Version: "v1", Template: "web",
		Image: "nginx@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/index.html"},
		delivery.ComposeTarget{Binary: "/usr/bin/false", Socket: "/run/docker.sock", EngineID: "fixture", Port: neighborPort}, dir)
	if err != nil {
		t.Fatal(err)
	}
	ca, sign := certificateBindingFixtureCA(t, dir)
	_, retiringCert := sign(retiring, "retiring", 201)
	_, keptCert := sign(kept, "kept", 202)
	path := filepath.Join(dir, "gateway.json")
	profile := delivery.GatewayProfile{Name: "sites", Version: "adopt", AdminSocket: filepath.Join(dir, "caddy.sock"),
		RootCA: ca, TLSPort: retirementFixturePort(t), Lifecycle: "adopt",
		Sites: []delivery.SiteBinding{{Domain: retiring, NativeLNMP: &release},
			{Domain: kept, Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")}}}
	startNativeGatewayFixture(t, dir, caddy, profile, []int{site.WebPort, neighborPort}, retiringCert, keptCert)
	retirementFixtureJSON(t, path, profile)
	gateway, err := delivery.LoadGateway(path)
	if err != nil {
		t.Fatal(err)
	}
	adopt, err := gateway.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, sent, err := gateway.Execute(ctx, adopt, true, allow); !ready || !sent || err != nil {
		t.Fatalf("adopt routes: %t %t %v", ready, sent, err)
	}
	profile.Version, profile.Lifecycle, profile.RetireDomains = "retire", "retire", []string{retiring}
	profile.Sites = profile.Sites[1:]
	hold := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	reclaim := os.Getenv("CMP_TEST_NATIVE_LNMP_RECLAIM") == "1"
	if reclaim {
		hold = time.Now().UTC().Truncate(time.Second).Add(12 * time.Second)
	}
	profile.Retirement = &delivery.GatewayRetirement{
		NativeLNMP: &release, Repository: repository, RecoveryPoint: point.Point.ID, RecoverySHA256: point.SHA256,
		ProtectUntil: &hold, ConsoleRecoveryPoints: []string{point.Point.ID},
	}
	if reclaim {
		profile.Retirement.ReclaimDirectory = filepath.Dir(site.MySQLData)
	}
	cfg := collectorConfig{GatewayProfiles: []string{path}}
	alias := profile
	alias.Sites = append([]delivery.SiteBinding{{Domain: "other-alias.example.test", NativeLNMP: &release}}, profile.Sites...)
	retirementFixtureJSON(t, path, alias)
	if _, err := delivery.LoadGateway(path); err == nil {
		t.Fatal("retirement accepted a live alias of the site being stopped")
	}
	prepare := func() (Operation, error) {
		retirementFixtureJSON(t, path, profile)
		targets, gateways, err := retirementTargets(ctx, cfg.GatewayProfiles)
		if err != nil {
			return Operation{}, err
		}
		key := profile.Name + "/" + profile.Version
		use := RetirementPreflightInput{Profile: key, GatewayRetirementSelection: delivery.GatewayRetirementSelection{
			Generation: targets[key].Generation, RecoveryPoint: point.Point.ID, RecoverySHA: point.SHA256, ProtectUntil: hold,
		}}
		plan, err := prepareRetirementPreflight(ctx, cfg, use, gateways[key])
		if err != nil {
			return Operation{}, err
		}
		return Operation{OperationInput: OperationInput{ID: "native-retirement", Plan: *plan}}, nil
	}
	profile.Retirement.NativeLNMP = &stale
	if _, err := prepare(); err == nil {
		t.Fatal("cross-release recovery point passed retirement preflight")
	}
	profile.Retirement.NativeLNMP = &release
	uuidPath := filepath.Join(site.MySQLData, "auto.cnf")
	original, err := os.ReadFile(uuidPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uuidPath, []byte("[auto]\nserver-uuid=00000000-0000-0000-0000-000000000001\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, mismatch := prepare()
	if err := os.WriteFile(uuidPath, original, 0600); err != nil {
		t.Fatal(err)
	}
	if mismatch == nil {
		t.Fatal("different MySQL UUID passed retirement preflight")
	}
	op, err := prepare()
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := delivery.ParseGatewayRetirementManifest(op.Plan.Manifest)
	if err != nil || len(manifest.NativeInvocations) != 3 || manifest.Application != site.Name || manifest.Reclaim {
		t.Fatalf("native retirement approval did not bind runtime instances: %v", err)
	}
	unit := func(suffix string) string { return "plumego-lnmp-" + site.Name + "-" + suffix + ".service" }
	nativeRetirementSystemctl(t, "restart", unit("php"))
	if state, sent, err := gatewayOperation(ctx, cfg, op, true, allow); state != "" || sent || err == nil ||
		retirementGatewayBody(t, ctx, profile, retiring) != "v3" {
		t.Fatalf("stale runtime approval accepted: %q %t %v", state, sent, err)
	}
	op, err = prepare()
	if err != nil {
		t.Fatal(err)
	}
	restorePayload := tamperNativeRecoveryPayload(t, filepath.Join(repository, point.Point.NativeLNMP.Configuration.Manifest.ID, "payload"))
	if state, sent, err := gatewayOperation(ctx, cfg, op, true, allow); state != "" || sent || err == nil {
		t.Fatalf("damaged recovery point reached site: %q %t %v", state, sent, err)
	}
	restorePayload()
	denied := errors.New("fixture lease expired")
	if state, sent, err := gatewayOperation(ctx, cfg, op, true, func(context.Context) error { return denied }); state != "" || sent || !errors.Is(err, denied) ||
		retirementGatewayBody(t, ctx, profile, retiring) != "v3" {
		t.Fatalf("denied write reached Caddy: %q %t %v", state, sent, err)
	}
	calls := 0
	interrupt := func(context.Context) error {
		calls++
		if calls == 3 {
			return denied
		}
		return nil
	}
	if state, sent, err := gatewayOperation(ctx, cfg, op, true, interrupt); state != "" || !sent || !errors.Is(err, denied) {
		t.Fatalf("partial native retirement: %q %t %v", state, sent, err)
	}
	if retiringBody, keptBody := retirementGatewayBody(t, ctx, profile, retiring), retirementGatewayBody(t, ctx, profile, kept); retiringBody == "v3" || keptBody != "neighbor" {
		t.Fatalf("route cutover affected the wrong site: %q %q", retiringBody, keptBody)
	}
	for suffix, want := range map[string]string{"nginx": "inactive", "php": "active", "mysql": "active"} {
		if got := nativeRetirementSystemctl(t, "show", "--property=ActiveState", "--value", unit(suffix)); got != want {
			t.Fatalf("%s after interrupted stop = %s, want %s", suffix, got, want)
		}
	}
	if _, err := delivery.RetireSiteRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256); !errors.Is(err, delivery.ErrRecoveryPointHeld) {
		t.Fatalf("retirement did not hold its backups: %v", err)
	}
	if state, sent, err := gatewayOperation(ctx, cfg, op, false, nil); state != "" || sent || err != nil {
		t.Fatalf("read-only recovery completed a partial stop: %q %t %v", state, sent, err)
	}
	if reclaim {
		hold = hold.Add(2 * time.Second)
	} else {
		hold = hold.Add(time.Hour)
	}
	resume, err := prepare()
	if err != nil || resume.Plan.SHA256 == op.Plan.SHA256 {
		t.Fatalf("partial retirement could not create a new approval plan: %v", err)
	}
	if state, sent, err := gatewayOperation(ctx, cfg, resume, true, allow); state != "retired" || !sent || err != nil {
		t.Fatalf("resume native stop: %q %t %v", state, sent, err)
	}
	if state, sent, err := gatewayOperation(ctx, cfg, resume, false, nil); state != "retired" || sent || err != nil {
		t.Fatalf("read back native retirement: %q %t %v", state, sent, err)
	}
	if got := retirementGatewayBody(t, ctx, profile, kept); got != "neighbor" {
		t.Fatalf("neighbor after retirement = %q", got)
	}
	for _, name := range []string{"nginx", "php", "mysql"} {
		if state := nativeRetirementSystemctl(t, "show", "--property=ActiveState", "--value", unit(name)); state != "inactive" {
			t.Fatalf("native unit %s remained %s", name, state)
		}
	}
	var deployed delivery.NativeLNMPProfile
	if err := delivery.DecodeFile(release.Profile, &deployed); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{deployed.MySQLData, filepath.Join(deployed.Content, "index.html"), release.Bundle} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("retirement lost retained resource: %v", err)
		}
	}
	if reclaim {
		reclaimed := verifyNativeReclaim(t, deployed, point, repository, resume, &hold, prepare, func(op Operation) {
			t.Helper()
			if state, sent, err := gatewayOperation(ctx, cfg, op, true, allow); state != "retired" || !sent || err != nil {
				t.Fatalf("approve new reclamation: %q %t %v", state, sent, err)
			}
		})
		if state, sent, err := gatewayOperation(ctx, cfg, reclaimed, false, nil); state != "retired" || sent || err != nil {
			t.Fatalf("reclaimed operation could not be observed without the source: %q %t %v", state, sent, err)
		}
		if got := retirementGatewayBody(t, ctx, profile, kept); got != "neighbor" {
			t.Fatalf("neighbor after reclamation = %q", got)
		}
	}
}

func nativeRetirementSystemctl(t *testing.T, args ...string) string {
	t.Helper()
	raw, err := exec.CommandContext(t.Context(), "/usr/bin/systemctl", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("systemctl %v: %v %s", args, err, raw)
	}
	return strings.TrimSpace(string(raw))
}
