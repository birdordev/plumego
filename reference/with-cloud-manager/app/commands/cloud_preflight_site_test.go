package commands

import (
	"context"
	"errors"
	"testing"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/vsphere"
)

func TestCloudPreflightSiteReads(t *testing.T) {
	vm, vmEntry, vmPath := newSitePreflightFixture(t, provider.VSphere, "")
	bmc, bmcEntry, bmcPath := newSitePreflightFixture(t, provider.Redfish, "")
	entries := []cloudPreflightCase{vmEntry, bmcEntry}
	lookup := preflightControllerProfiles(t, map[string]string{vmEntry.CredentialRef: vmPath, bmcEntry.CredentialRef: bmcPath})
	report, err := runCloudPreflightFixture(t, 2, entries, lookup, nil)
	if err != nil || !report.Passed || len(report.Cases) != 2 {
		t.Fatalf("site preflight = %+v, %v", report, err)
	}
	for i, result := range report.Cases {
		if !result.Completed || !result.Passed || result.Objects != 2 || result.Pages != 1 || result.Requests != entries[i].MaxRequests {
			t.Errorf("incomplete site preflight report: %+v", result)
		}
	}
	if vm.requests.Load() != 8 || vm.logouts.Load() != 1 || vm.destroyed.Load() != 1 || bmc.requests.Load() != 5 {
		t.Fatal("preflight did not finish or clean up both approved sites")
	}
	repeated, err := runCloudPreflightFixture(t, 2, entries, lookup, nil)
	if err != nil || !repeated.Passed || repeated.ManifestSHA256 != report.ManifestSHA256 ||
		repeated.BuildRevision != report.BuildRevision || vm.requests.Load() != 16 || bmc.requests.Load() != 10 {
		t.Fatalf("same site manifest did not pass twice: %+v, %v", repeated, err)
	}
	vmEntry.CredentialRef, bmcEntry.CredentialRef = "", ""
	report, err = runCloudPreflightFixture(t, 1, []cloudPreflightCase{vmEntry, bmcEntry}, func(key string) string {
		switch key {
		case "CLOUD_MANAGER_VSPHERE_PROFILE":
			return vmPath
		case "CLOUD_MANAGER_REDFISH_PROFILE":
			return bmcPath
		default:
			return ""
		}
	}, nil)
	if err != nil || !report.Passed || vm.requests.Load() != 24 || bmc.requests.Load() != 15 ||
		vm.logins.Load() != vm.logouts.Load() || vm.views.Load() != vm.destroyed.Load() {
		t.Fatalf("repeated site preflight = %+v, %v", report, err)
	}
}

func TestCloudPreflightRedfishSessionBudget(t *testing.T) {
	for _, tc := range []struct {
		name, mode, issue string
		budget, requests  int
		logouts           int32
		completed         bool
	}{
		{name: "inventory and logout", mode: "session", budget: 7, requests: 7, logouts: 1, completed: true},
		{name: "deny login without cleanup slot", mode: "session", budget: 2, requests: 1, issue: "request_budget_exhausted"},
		{name: "reserve logout before inventory", mode: "session", budget: 3, requests: 3, logouts: 1, issue: "request_budget_exhausted"},
		{name: "failed logout", mode: "session logout denied", budget: 7, requests: 7, logouts: 1, completed: true, issue: "session_cleanup_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bmc, entry, path := newSitePreflightFixture(t, provider.Redfish, tc.mode)
			entry.MaxRequests = tc.budget
			lookup := preflightControllerProfiles(t, map[string]string{entry.CredentialRef: path})
			report, err := runCloudPreflightFixture(t, 2, []cloudPreflightCase{entry}, lookup, nil)
			if len(report.Cases) != 1 || (err != nil) != (tc.issue != "") {
				t.Fatalf("unexpected Redfish preflight result: %+v %v", report, err)
			}
			got := report.Cases[0]
			if got.Issue != tc.issue || got.Completed != tc.completed || got.Passed != (tc.issue == "") ||
				got.Requests != tc.requests || int(bmc.requests.Load()) != tc.requests ||
				bmc.logins.Load() != tc.logouts || bmc.logouts.Load() != tc.logouts {
				t.Fatalf("incorrect session accounting: %+v, logins=%d logouts=%d remote requests=%d", got,
					bmc.logins.Load(), bmc.logouts.Load(), bmc.requests.Load())
			}
		})
	}
}

func TestCloudPreflightSiteFailureBounds(t *testing.T) {
	for _, tc := range []struct {
		name, vendor, failure, issue           string
		budget                                 int
		attempted, reached, logouts, destroyed int32
		completed                              bool
		region                                 string
	}{
		{name: "vSphere budget before login", vendor: provider.VSphere, budget: 2, issue: "request_budget_exhausted", attempted: 1, reached: 1},
		{name: "vSphere budget before view", vendor: provider.VSphere, budget: 5, issue: "request_budget_exhausted", attempted: 4, reached: 4, logouts: 1},
		{name: "vSphere budget before continuation", vendor: provider.VSphere, budget: 7, issue: "request_budget_exhausted", attempted: 7, reached: 7, logouts: 1, destroyed: 1},
		{name: "vSphere wrong remote UUID", vendor: provider.VSphere, failure: "wrong remote identity", issue: "unauthorized", attempted: 1, reached: 1},
		{name: "vSphere outside allowed datacenters", vendor: provider.VSphere, region: "datacenter-10", issue: "profile_scope_mismatch"},
		{name: "vSphere view cleanup denied", vendor: provider.VSphere, failure: "destroy denied", issue: "unauthorized", attempted: 8, reached: 8, logouts: 1, destroyed: 1},
		{name: "vSphere logout denied", vendor: provider.VSphere, failure: "logout denied", issue: "session_cleanup_failed", attempted: 8, reached: 8,
			logouts: 1, destroyed: 1, completed: true},
		{name: "vSphere unknown CA", vendor: provider.VSphere, failure: "unknown ca", issue: "transient", attempted: 1},
		{name: "Redfish unknown CA", vendor: provider.Redfish, failure: "unknown ca", issue: "transient", attempted: 1},
		{name: "Redfish wrong remote UUID", vendor: provider.Redfish, failure: "wrong remote identity", issue: "unauthorized", attempted: 1, reached: 1},
		{name: "Redfish outside allowed site", vendor: provider.Redfish, region: "unapproved-site", issue: "profile_scope_mismatch"},
		{name: "Redfish budget before second system collection page", vendor: provider.Redfish, budget: 3, issue: "request_budget_exhausted", attempted: 3, reached: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, entry, path := newSitePreflightFixture(t, tc.vendor, tc.failure)
			if tc.budget != 0 {
				entry.MaxRequests = tc.budget
			}
			if tc.region != "" {
				entry.Region = tc.region
			}
			lookup := preflightControllerProfiles(t, map[string]string{entry.CredentialRef: path})
			report, err := runCloudPreflightFixture(t, 2, []cloudPreflightCase{entry}, lookup, nil)
			if err == nil || report.Passed || len(report.Cases) != 1 {
				t.Fatalf("rejected site produced an unexpected report: %+v, %v", report, err)
			}
			result := report.Cases[0]
			if result.Passed || result.Issue != tc.issue || result.Completed != tc.completed || result.Requests != int(tc.attempted) ||
				f.requests.Load() != tc.reached || f.logouts.Load() != tc.logouts || f.destroyed.Load() != tc.destroyed ||
				f.logins.Load() != f.logouts.Load() || f.views.Load() != f.destroyed.Load() {
				t.Fatalf("result=%+v reached=%d logins=%d logouts=%d views=%d destroyed=%d", result, f.requests.Load(),
					f.logins.Load(), f.logouts.Load(), f.views.Load(), f.destroyed.Load())
			}
		})
	}
}

func TestCloudPreflightSiteBudgetAllowsReservedCleanupAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	budget := &preflightRequestBudget{ctx: ctx, max: 4}
	for _, class := range []vsphere.RequestClass{vsphere.RequestLogin, vsphere.RequestCreateView} {
		if err := budget.takeVSphere(ctx, class); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	cleanup := context.WithoutCancel(ctx)
	if err := budget.takeVSphere(cleanup, vsphere.RequestInventory); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled probe kept reading: %v", err)
	}
	for range 2 {
		if err := budget.takeVSphere(cleanup, vsphere.RequestCleanup); err != nil {
			t.Fatal(err)
		}
	}
	if requests, exhausted := budget.finish(); requests != 4 || exhausted {
		t.Fatalf("unexpected request accounting: %d exhausted=%t", requests, exhausted)
	}
}
