package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveFirewallBrowserPreflight(t *testing.T) {
	path := os.Getenv("CMP_TEST_FIREWALL_BROWSER_PROFILE")
	peer := os.Getenv("CMP_TEST_FIREWALL_PEER_NAMESPACE")
	if path == "" || peer == "" {
		t.Skip("requires a dedicated nftables fixture with an isolated network peer")
	}
	var profile delivery.FirewallApprovalProfile
	if err := delivery.DecodeFile(path, &profile); err != nil {
		t.Fatal(err)
	}
	var guard delivery.FirewallGuard
	if err := delivery.DecodeFile(profile.Guard, &guard); err != nil || filepath.Dir(guard.Namespace) != "/run/netns" || filepath.Base(guard.Namespace) == peer {
		t.Fatalf("named private firewall and peer namespaces required: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(guard.RollbackSeconds+45)*time.Second)
	defer cancel()
	firewallHTTPListener(t, "198.18.42.1:18881")
	firewallHTTPListener(t, "198.18.42.1:18882")
	probeFirewallPort(t, ctx, peer, "18881", true)
	probeFirewallPort(t, ctx, peer, "18882", true)
	profiles := []string{path}
	targets, locations, err := firewallCatalog(ctx, profiles)
	if err != nil || len(targets) != 1 {
		t.Fatalf("catalog: %v %v", targets, err)
	}
	key := (firewallTarget{Name: profile.Name, Version: profile.Version}).key()
	target := targets[key]
	first, err := prepareFirewallPreflight(ctx, locations[key], target)
	if err != nil || !first.valid() {
		t.Fatalf("prepare: %+v %v", first, err)
	}
	manifest, valid := first.firewallManifest()
	if !valid || manifest.Summary.CurrentRules != 0 || len(manifest.Summary.Block) != 1 || manifest.Summary.ProtectedTCP[0] != 18881 {
		t.Fatalf("unexpected preview: %+v", manifest.Summary)
	}
	if output := os.Getenv("CMP_TEST_FIREWALL_BROWSER_PLAN_FILE"); output != "" {
		raw, err := json.Marshal(first)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	probeFirewallPort(t, ctx, peer, "18882", true)
	config := collectorConfig{FirewallChanges: profiles, FirewallConsole: true, OperationWorkers: 1}
	denied := errors.New("authorization revoked")
	firstOp := Operation{OperationInput: OperationInput{ID: "firewall-web-initial", Plan: *first}}
	state, dispatched, err := managedFirewallOperation(ctx, config, firstOp, true, func(context.Context) error { return denied })
	if !errors.Is(err, denied) || state != "" || dispatched {
		t.Fatalf("revoked operation dispatched: %q %t %v", state, dispatched, err)
	}
	if _, err := delivery.FirewallChangeStatus(ctx, guard.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized attempt left a journal: %v", err)
	}
	gates := 0
	allow := func(context.Context) error { gates++; return nil }
	state, dispatched, err = managedFirewallOperation(ctx, config, firstOp, true, allow)
	if err != nil || state != firewallGuarded || !dispatched || gates != 2 || first.matchesState(state) {
		t.Fatalf("initial apply: %q %t %d %v", state, dispatched, gates, err)
	}
	probeFirewallPort(t, ctx, peer, "18881", true)
	probeFirewallPort(t, ctx, peer, "18882", false)
	ticket, err := delivery.FirewallChangeStatus(ctx, guard.StateDir)
	if err != nil || ticket.State != "pending" {
		t.Fatalf("pending journal: %+v %v", ticket, err)
	}
	if _, err := delivery.ConfirmFirewallChange(ctx, guard.StateDir, ticket.Attempt, ticket.AppliedSHA256); err != nil {
		t.Fatal(err)
	}
	config.FirewallConsole = false
	state, dispatched, err = managedFirewallOperation(ctx, config, firstOp, false, nil)
	if err != nil || state != firewallConfirmed || dispatched || !first.matchesState(state) {
		t.Fatalf("confirmed readback after catalog withdrawal: %q %t %v", state, dispatched, err)
	}
	config.FirewallConsole = true
	stale := firstOp
	stale.ID = "firewall-web-stale"
	state, dispatched, err = managedFirewallOperation(ctx, config, stale, true, allow)
	if !errors.Is(err, ErrConflict) || state != "" || dispatched || gates != 2 {
		t.Fatalf("stale preflight dispatched: %q %t %d %v", state, dispatched, gates, err)
	}
	var nextRules delivery.FirewallProfile
	if err := delivery.DecodeFile(profile.Rules, &nextRules); err != nil {
		t.Fatal(err)
	}
	nextRules.Block = nil
	raw, err := json.Marshal(nextRules)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile.Rules, raw, 0600); err != nil {
		t.Fatal(err)
	}
	targets, _, err = firewallCatalog(ctx, profiles)
	if err != nil {
		t.Fatal(err)
	}
	second, err := prepareFirewallPreflight(ctx, path, targets[key])
	if err != nil || second.BaselineSHA256 != ticket.AppliedSHA256 {
		t.Fatalf("second preflight did not read the live baseline: %+v %v", second, err)
	}
	secondOp := Operation{OperationInput: OperationInput{ID: "firewall-web-unconfirmed", Plan: *second}}
	state, dispatched, err = managedFirewallOperation(ctx, config, secondOp, true, allow)
	if err != nil || state != firewallGuarded || !dispatched || gates != 4 {
		t.Fatalf("second apply: %q %t %d %v", state, dispatched, gates, err)
	}
	probeFirewallPort(t, ctx, peer, "18881", true)
	probeFirewallPort(t, ctx, peer, "18882", true)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, dispatched, err = managedFirewallOperation(ctx, config, secondOp, false, nil)
		if err != nil || dispatched {
			t.Fatalf("rollback readback: %q %t %v", state, dispatched, err)
		}
		if state == "firewall_reverted" {
			probeFirewallPort(t, ctx, peer, "18881", true)
			probeFirewallPort(t, ctx, peer, "18882", false)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("systemd did not restore the previous rules: %q", state)
		case <-ticker.C:
		}
	}
}

func firewallHTTPListener(t *testing.T, address string) {
	t.Helper()
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: listener, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}}
	srv.Start()
	t.Cleanup(srv.Close)
}

func probeFirewallPort(t *testing.T, ctx context.Context, peer, port string, allowed bool) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "/usr/sbin/ip", "netns", "exec", peer, "/usr/bin/curl", "--noproxy", "*",
		"--fail", "--silent", "--show-error", "--connect-timeout", "1", "--max-time", "2", "http://198.18.42.1:"+port)
	output, err := cmd.CombinedOutput()
	if allowed && err != nil {
		t.Fatalf("protected port %s failed: %v %s", port, err, output)
	}
	var exit *exec.ExitError
	if !allowed && (!errors.As(err, &exit) || exit.ExitCode() != 28) {
		t.Fatalf("blocked port %s did not time out: %v %s", port, err, output)
	}
}
