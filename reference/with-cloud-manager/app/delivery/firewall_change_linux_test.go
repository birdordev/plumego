package delivery

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveFirewallGuardInDisposableNetwork(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_FIREWALL") != "1" {
		t.Skip("requires an isolated network namespace with nftables")
	}
	identity, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	p := FirewallProfile{HostID: identity, NFT: "/usr/sbin/nft", ProtectedTCP: []uint16{22}, Block: []FirewallRule{
		{Source: netip.MustParsePrefix("192.0.2.0/24"), Protocol: "tcp", Port: 8080},
	}, ScanScope: "isolated", ScanPorts: []uint16{22, 443, 8080}}
	ctx := t.Context()
	if err := p.firewallTransaction(ctx, "add table inet plumego_test_foreign\n", false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.firewallTransaction(context.Background(), "destroy table inet plumego_test_foreign\ndestroy table inet "+firewallTable+"\n", false); err != nil {
			t.Error(err)
		}
	})
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity = ""
	ticketA := applyFirewallFixture(t, p, dir, &identity)
	if identity != ticketA.Attempt || ticketA.State != "pending" || ticketA.AppliedSHA256 == "" {
		t.Fatalf("missing persisted rollback ticket: %+v", ticketA)
	}
	if _, err := finishFirewallChange(ctx, dir, ticketA.Attempt, "", time.Now); err == nil {
		t.Fatal("early timer bypassed the confirmation deadline")
	}
	if _, err := ConfirmFirewallChange(ctx, dir, ticketA.Attempt, strings.Repeat("0", 64)); err == nil {
		t.Fatal("incorrect fingerprint confirmed")
	}
	if result, err := ConfirmFirewallChange(ctx, dir, ticketA.Attempt, ticketA.AppliedSHA256); err != nil || result.State != "confirmed" {
		t.Fatalf("confirm failed: %+v %v", result, err)
	}

	p.Block[0].Port = 8081
	ticketB := applyFirewallFixture(t, p, dir, &identity)
	if result, err := RollbackExpiredFirewallChange(ctx, dir, ticketA.Attempt); err != nil || result.State != "superseded" {
		t.Fatalf("stale timer touched a newer transaction: %+v %v", result, err)
	}
	if current, err := p.checkFirewallRevision(ctx, ticketB.AppliedSHA256); err != nil || current.owner != firewallOwner+":"+ticketB.Attempt {
		t.Fatalf("current candidate did not load: %+v %v", current, err)
	}
	afterDeadline := func() time.Time { return ticketB.Deadline.Add(time.Second) }
	result, err := finishFirewallChange(ctx, dir, ticketB.Attempt, "", afterDeadline)
	if err != nil || result.State != "rolled_back" {
		t.Fatalf("rollback failed: %+v %v", result, err)
	}
	restored, err := p.checkFirewallRevision(ctx, ticketA.AppliedSHA256)
	if err != nil || restored.owner != firewallOwner+":"+ticketA.Attempt {
		t.Fatalf("rollback did not restore first confirmed rules: %v", err)
	}
	for _, table := range restored.tables {
		if table.Family == "inet" && table.Name == "plumego_test_foreign" && !table.Owned {
			return
		}
	}
	t.Fatal("rollback touched a foreign table")
}

func applyFirewallFixture(t *testing.T, p FirewallProfile, dir string, armed *string) FirewallChange {
	t.Helper()
	preview, _, err := p.previewFirewall(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	change, err := p.applyFirewallChange(t.Context(), dir, preview.PlanSHA256, time.Minute,
		func(ctx context.Context, _, attempt string, _ time.Duration) error {
			*armed = attempt
			_, err := p.checkFirewallRevision(ctx, preview.BaselineSHA256)
			return err
		}, firewallWriteApproval{})
	if err != nil {
		t.Fatal(err)
	}
	return change
}

func TestLiveFirewallRefusesWriteWithoutTimer(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_FIREWALL") != "1" {
		t.Skip("requires an isolated network namespace with nftables")
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	p := FirewallProfile{HostID: host, NFT: "/usr/sbin/nft", ProtectedTCP: []uint16{22}}
	preview, _, err := p.previewFirewall(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("timer is not running")
	result, err := p.applyFirewallChange(t.Context(), dir, preview.PlanSHA256, time.Minute,
		func(context.Context, string, string, time.Duration) error { return broken }, firewallWriteApproval{})
	if !errors.Is(err, broken) || result.State != "aborted" {
		t.Fatalf("timer failure was hidden: %+v %v", result, err)
	}
	if _, err := p.checkFirewallRevision(t.Context(), preview.BaselineSHA256); err != nil {
		t.Fatal("timer failure changed the rules")
	}
}
