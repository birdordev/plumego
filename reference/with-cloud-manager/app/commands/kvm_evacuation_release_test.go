package commands

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/kvm"
)

func TestEvacuationPolicyPinsBackupAndNetwork(t *testing.T) {
	base, err := url.Parse("https://cloud-manager.example.net")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	p := evacuationReleasePolicy{
		Version: 1, Tenant: "lab", Project: "compute", Site: "site-a", APIBase: base.String(),
		APIRevision: strings.Repeat("a", 40), ReviewerPublicKey: strings.Repeat("ab", 32),
		From: now.Add(-time.Minute), Until: now, VM: "4b97ab16-6a68-4d81-a860-1bcab1fd184b",
		Migration: "evacuation-1", SourceHost: "host-one", TargetHost: "host-two",
		SourceUUID: "4b97ab16-6a68-4d81-a860-1bcab1fd184c", TargetUUID: "4b97ab16-6a68-4d81-a860-1bcab1fd184d",
		BMCSystemUUID: "4b97ab16-6a68-4d81-a860-1bcab1fd184e", FenceGeneration: 3, Networks: []string{"app", "backup"},
		IPv4: "10.8.9.10", Image: "backup-1", ImageSHA256: strings.Repeat("a", 64), GuestSHA256: strings.Repeat("b", 64),
		MaxRPOMillis: new(int64(60_000)), MaxRTOMillis: 120_000,
	}
	for _, c := range []struct {
		name   string
		change func(*evacuationReleasePolicy)
	}{
		{name: "approved"},
		{name: "target shares source identity", change: func(p *evacuationReleasePolicy) { p.TargetUUID = p.SourceUUID }},
		{name: "zero host identity", change: func(p *evacuationReleasePolicy) { p.TargetUUID = "00000000-0000-0000-0000-000000000000" }},
		{name: "destination origin drift", change: func(p *evacuationReleasePolicy) { p.APIBase += "/different" }},
		{name: "repeated network", change: func(p *evacuationReleasePolicy) { p.Networks = []string{"app", "app"} }},
		{name: "missing checkpoint hash", change: func(p *evacuationReleasePolicy) { p.GuestSHA256 = "" }},
		{name: "implicit recovery point limit", change: func(p *evacuationReleasePolicy) { p.MaxRPOMillis = nil }},
		{name: "IPv6 instead of approved IPv4", change: func(p *evacuationReleasePolicy) { p.IPv4 = "2001:db8::1" }},
		{name: "unclosed window", change: func(p *evacuationReleasePolicy) { p.Until = now.Add(time.Hour) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			policy := p
			if c.change != nil {
				c.change(&policy)
			}
			raw, err := json.Marshal(policy)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := readEvacuationPolicy(raw, base, p.Tenant, p.Project); (err != nil) != (c.change != nil) {
				t.Fatalf("unexpected policy verification result: %v", err)
			}
		})
	}
}

func TestEvacuationLedgerBindsApprovedTarget(t *testing.T) {
	const vm = "4b97ab16-6a68-4d81-a860-1bcab1fd184b"
	at := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	address := kvm.IPv4Assignment{Address: "10.8.9.10", MAC: kvm.IPv4MAC("10.8.9.10")}
	p := evacuationReleasePolicy{Site: "site-a", SourceHost: "source", TargetHost: "target", VM: vm, FenceGeneration: 4,
		IPv4: address.Address, Networks: []string{"app"}}
	reviewed := at.Add(2 * time.Second)
	r := evacuationRecords{
		Migration: kvm.ColdMigration{VM: vm, SourcePlacement: "old", TargetGeneration: 2, VMRevision: 5,
			ColdMigrationInput: kvm.ColdMigrationInput{Placement: "new"}, Requester: "admin", Reviewer: "reviewer", RequestedAt: at, ReviewedAt: &reviewed},
		SourcePlacement: kvm.Placement{ID: "old", Site: "site-a", Host: "source", Generation: 3, State: "released", Network: "app", BootVolumeRetained: true, IPv4Assignment: address},
		TargetPlacement: kvm.Placement{ID: "new", Site: "site-a", Host: "target", Generation: 2, State: "bound", Network: "app", EvacuationVM: vm, IPv4Assignment: address},
	}
	e := signedEvacuationEvidence{RunningRevision: 8, RestoredAt: at.Add(5 * time.Second)}
	target := kvm.Host{HostSpec: kvm.HostSpec{Agent: "target-agent"}}
	h := kvm.VMHistory{VM: vm, SnapshotRevision: 8, Events: []kvm.VMHistoryEvent{
		{Revision: 8, Host: "target", Placement: "new", Actor: "target-agent", Action: "vm_running", State: "running", Observation: "running", OccurredAt: at.Add(4 * time.Second)},
		{Revision: 7, Host: "target", Placement: "new", Actor: "target-agent", Action: "vm_start", State: "starting", OccurredAt: at.Add(3 * time.Second)},
		{Revision: 6, Host: "target", Placement: "new", Actor: "reviewer", Action: "vm_cold_handoff", State: "queued", OccurredAt: at.Add(time.Second)},
	}}
	if !r.placementsMatch(p) || !r.bindTargetHistory(h, target, p, e) {
		t.Fatal("approved placement or history rejected")
	}
	changed := r
	changed.TargetPlacement.Address = "10.8.9.11"
	if changed.placementsMatch(p) {
		t.Fatal("changed IPv4 was accepted")
	}
	changed = r
	changed.SourcePlacement.BootVolumeRetained = false
	if changed.placementsMatch(p) {
		t.Fatal("loss of source volume was accepted")
	}
	h.Events[1].Placement = "old"
	if r.bindTargetHistory(h, target, p, e) {
		t.Fatal("mixed placement history was accepted")
	}
	h.Events[1].Placement = "new"
	h.Events[2].Actor = r.Migration.Requester
	if r.bindTargetHistory(h, target, p, e) {
		t.Fatal("handoff by requester was accepted")
	}
}
