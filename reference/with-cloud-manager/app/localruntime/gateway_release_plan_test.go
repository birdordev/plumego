package localruntime

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
)

func TestGatewayReleaseReceiptFitsMaximumRoutePreview(t *testing.T) {
	t.Parallel()
	target := gatewayReleaseTarget{Name: "sites", Version: strings.Repeat("v", 64), Generation: digest([]byte("gateway"))}
	plan := OperationPlan{Kind: "site-gateway", Target: target.Name, Version: target.Version, Action: "apply",
		ArtifactSHA256: target.Generation, BaselineSHA256: digest([]byte("routes"))}
	manifest := gatewayReleaseManifest{Target: target}
	for i := range 24 {
		domain := fmt.Sprintf("%02d%s.%s.%s.%s", i, strings.Repeat("a", 61), strings.Repeat("b", 63),
			strings.Repeat("c", 63), strings.Repeat("d", 61))
		manifest.Changes = append(manifest.Changes, delivery.GatewayReleaseChange{Domain: domain, Action: "update", Diff: &delivery.GatewayRouteDiff{
			Backend: true, Routing: true, Access: &delivery.GatewayAccessDiff{Before: 22, After: 22, Added: 10, Removed: 10, Reordered: true},
		}})
		manifest.ProjectOrigins = append(manifest.ProjectOrigins, delivery.GatewayProjectOrigin{
			Domain: domain, Project: strings.Repeat("a", 52), Version: target.Version, RevisionSHA256: digest([]byte(domain)),
		})
	}
	if err := plan.setGatewayReleaseManifest(manifest); err != nil {
		t.Fatal(err)
	}
	receipt := connectorPreflightReceipt{Plan: &plan, Status: "ready", Lease: strings.Repeat("a", 26)}
	raw, err := json.Marshal(receipt)
	if err != nil || !receipt.valid() || int64(len(raw)) > gatewayReleasePreflightHTTP().receiptLimit {
		t.Fatalf("valid maximum route preview exceeds receipt contract: %d bytes, error: %v", len(raw), err)
	}
}

func TestMatchApprovedGatewayReleasePreservesLegacyAndBindsDetailedDiff(t *testing.T) {
	t.Parallel()
	target := gatewayReleaseTarget{Name: "sites", Version: "v2", Generation: digest([]byte("gateway"))}
	diff := &delivery.GatewayRouteDiff{Backend: true}
	manifest := gatewayReleaseManifest{Target: target, Changes: []delivery.GatewayReleaseChange{
		{Domain: "example.test", Action: "update", Diff: diff},
	}}
	fresh := OperationPlan{Kind: "site-gateway", Target: target.Name, Version: target.Version, Action: "apply",
		ArtifactSHA256: target.Generation, BaselineSHA256: digest([]byte("routes"))}
	if err := fresh.setGatewayReleaseManifest(manifest); err != nil || !fresh.valid() {
		t.Fatalf("invalid detailed release plan: %v", err)
	}
	check := func(approved OperationPlan, want bool) {
		t.Helper()
		m, valid := approved.gatewayReleaseManifest()
		if !valid {
			t.Fatal("invalid approved fixture")
		}
		if matched, err := matchApprovedGatewayRelease(approved, m, fresh); err != nil || matched != want {
			t.Fatalf("gateway approval match = %t, want %t, error: %v", matched, want, err)
		}
	}
	check(fresh, true)
	legacy := fresh
	manifest.Changes[0].Diff = nil
	if err := legacy.setGatewayReleaseManifest(manifest); err != nil {
		t.Fatal(err)
	}
	check(legacy, true)
	stale := legacy
	stale.BaselineSHA256 = digest([]byte("unexpected-current-routes"))
	if err := stale.setGatewayReleaseManifest(manifest); err != nil {
		t.Fatal(err)
	}
	check(stale, false)
	tampered := fresh
	manifest.Changes[0].Diff = &delivery.GatewayRouteDiff{Routing: true}
	if err := tampered.setGatewayReleaseManifest(manifest); err != nil {
		t.Fatal(err)
	}
	check(tampered, false)
	adopt := fresh
	manifest.Changes[0] = delivery.GatewayReleaseChange{Domain: "example.test", Action: "adopt"}
	if err := adopt.setGatewayReleaseManifest(manifest); err != nil || adopt.valid() {
		t.Fatalf("adoption preview accepted as a release: %v", err)
	}
	adopt.Action = "adopt"
	if err := adopt.setGatewayReleaseManifest(manifest); err != nil || !adopt.valid() {
		t.Fatalf("invalid adoption preview: %v", err)
	}
	check(adopt, false)
}
