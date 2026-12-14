//go:build linux || darwin

package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSiteQuarantineApprovalFencesGenerationAndLease(t *testing.T) {
	t.Parallel()
	f := newQuarantineFixture(t)
	ctx := t.Context()
	profile := SiteQuarantineApprovalProfile{Name: "website", Version: "v1", Tenant: "tenant", Project: "project", Connector: "site",
		IntegrityProfile: f.config, Vault: f.vault}
	content := []byte("review fixture")
	digest := sum(content)
	const path = "public/review.bin"
	source := filepath.Join(f.site, path)
	quarantineFixtureFile(t, source, content, 0600)
	first, err := PlanSiteQuarantine(ctx, profile, "first", path, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	quarantineFixtureFile(t, source, content, 0600)
	calls := 0
	gate := func(context.Context) error {
		calls++
		return nil
	}
	if _, dispatched, err := ExecuteSiteQuarantine(ctx, profile, first, true, gate); dispatched || err == nil || calls != 0 {
		t.Fatalf("same-content replacement reached authorization: calls=%d, dispatched=%v, err=%v", calls, dispatched, err)
	}
	intent, err := PlanSiteQuarantine(ctx, profile, "second", path, digest)
	if err != nil {
		t.Fatal(err)
	}
	denied := errors.New("lease expired")
	expire := func(context.Context) error {
		calls++
		if calls >= 2 {
			return denied
		}
		return nil
	}
	if _, dispatched, err := ExecuteSiteQuarantine(ctx, profile, intent, true, expire); dispatched || !errors.Is(err, denied) {
		t.Fatalf("lease expiration did not fence rename: dispatched=%v, err=%v", dispatched, err)
	}
	if _, err := QuarantineSiteFile(ctx, f.config, f.vault, intent.ID, path, digest); err == nil {
		t.Fatal("local retry bypassed the pending approved move")
	}
	assertPrivateQuarantineArtifact(t, source, content)
	receipt, dispatched, err := ExecuteSiteQuarantine(ctx, profile, intent, false, nil)
	if err != nil || dispatched || receipt.State != "prepared" {
		t.Fatalf("observation mutated prepared work: %+v, %v, %v", receipt, dispatched, err)
	}
	receipt, dispatched, err = ExecuteSiteQuarantine(ctx, profile, intent, true, gate)
	if err != nil || !dispatched || receipt.State != "isolated" {
		t.Fatalf("approved execution: %+v, %v, %v", receipt, dispatched, err)
	}
	receipt, dispatched, err = ExecuteSiteQuarantine(ctx, profile, intent, false, nil)
	if err != nil || dispatched || receipt.State != "isolated" {
		t.Fatalf("observation did not attest the existing isolation: %+v, %v, %v", receipt, dispatched, err)
	}
	tampered := intent
	tampered.BaselineSHA256 = first.BaselineSHA256
	if _, _, err := ExecuteSiteQuarantine(ctx, profile, tampered, false, nil); err == nil {
		t.Fatal("read-only evidence accepted a differently approved generation")
	}
}
