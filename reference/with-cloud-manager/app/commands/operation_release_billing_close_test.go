package commands

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/provider"
)

func TestReleaseBillingCloseReplaysOriginalManifest(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		calls       int32
	}{
		{name: "three-clouds", calls: 1},
		{name: "pull-evidence-replayed", calls: 1},
		{name: "signed-but-tampered", issue: "billing_close_archive_unverified"},
		{name: "missing-provider", issue: "billing_close_manifest_mismatch"},
		{name: "required-pull-evidence-missing", issue: "billing_close_manifest_mismatch"},
		{name: "wrong-archive-scope", issue: "billing_close_archive_mismatch"},
		{name: "archive-past-window", issue: "billing_close_archive_mismatch"},
		{name: "replay-on-stale-api", issue: "billing_close_live_unverified", calls: 1},
		{name: "standby", issue: "billing_close_live_unverified", calls: 1},
		{name: "replay-reported-drift", issue: "billing_close_live_mismatch", calls: 1},
		{name: "manifest-digest-changed", issue: "billing_close_live_mismatch", calls: 1},
		{name: "pull-evidence-unverified", issue: "billing_close_live_mismatch", calls: 1},
		{name: "allocation-revision-changed", issue: "billing_close_live_mismatch", calls: 1},
		{name: "replay-before-archive", issue: "billing_close_live_mismatch", calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			files, raw, live := fixtureReleaseBillingClose(t, &f, tc.name)
			if tc.name == "signed-but-tampered" {
				writeReleaseFixture(t, f.root, files.Report.Path, []byte("changed after signing"))
			}
			f.headers = func(r *http.Request, h http.Header) {
				revision := f.policy.Revision
				if tc.name == "replay-on-stale-api" && r.Method == http.MethodPost {
					revision = strings.Repeat("b", 40)
				}
				h.Set(models.BuildRevisionHeader, revision)
			}
			var calls atomic.Int32
			f.additionalRead = func(r *http.Request) any {
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/billing/close-verification") {
					return nil
				}
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, raw) || r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
					t.Error("release did not replay the approved original bytes at the scoped endpoint")
				}
				return live
			}
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if tc.name == "standby" && r.Method == http.MethodPost {
					return http.StatusServiceUnavailable, nil
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, withBillingCloseEvidence(t, files), nil)
			passed := tc.issue == ""
			result := report.BillingClose
			if result == nil || result.Passed != passed || result.Issue != tc.issue || (err == nil) != passed ||
				report.Passed != passed || calls.Load() != tc.calls {
				t.Fatalf("release passed=%v billing=%+v calls=%d err=%v", report.Passed, result, calls.Load(), err)
			}
			if passed && (result.Accounts != 3 || result.AllocationTotals != 2 || result.ArchivedAsOf == nil || result.LiveAsOf == nil) {
				t.Fatalf("missing month-close coverage: %+v", result)
			}
		})
	}
}

func TestReleaseBillingCloseRequiresAuthorizedArchiveAndSigning(t *testing.T) {
	for _, name := range []string{"no-build-pinning", "missing", "unapproved", "wrong-manifest-digest", "invalid-signature"} {
		t.Run(name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			files, _, _ := fixtureReleaseBillingClose(t, &f, "")
			var signature func([]byte)
			switch name {
			case "no-build-pinning":
				f.policy.RequireAPIRevision = false
			case "missing":
				files = nil
			case "unapproved":
				f.policy.BillingClose = nil
			case "wrong-manifest-digest":
				f.policy.BillingClose.ManifestSHA256 = strings.Repeat("0", 64)
			case "invalid-signature":
				signature = func(value []byte) { value[0] ^= 1 }
			}
			report, err := f.run(t, serveReleaseFixture(t, f, nil), withBillingCloseEvidence(t, files), signature)
			if err == nil || report.Version != 0 {
				t.Fatalf("invalid selection produced a report: %+v %v", report, err)
			}
		})
	}
}

func TestPrepareReleaseBillingCloseUsesLiveReplay(t *testing.T) {
	for _, name := range []string{"matched", "replay-reported-drift"} {
		t.Run(name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			files, _, live := fixtureReleaseBillingClose(t, &f, name)
			f.headers = func(_ *http.Request, h http.Header) {
				h.Set(models.BuildRevisionHeader, f.policy.Revision)
			}
			f.additionalRead = func(r *http.Request) any {
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/billing/close-verification") {
					return nil
				}
				return live
			}
			server := serveReleaseFixture(t, f, nil)
			f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", strings.Repeat("a", 64)
			raw, err := json.Marshal(f.policy)
			if err != nil {
				t.Fatal(err)
			}
			path := writeReleaseFixture(t, t.TempDir(), "policy.json", raw)
			selection := signedOperationEvidence{Version: 1, Cases: f.records, BillingClose: files}
			var output bytes.Buffer
			err = runReleaseSelection(t, server, f.root, path, selection, &output)
			if name == "replay-reported-drift" {
				if err == nil || !strings.Contains(err.Error(), "billing_close_live_mismatch") || output.Len() != 0 {
					t.Fatalf("prepared evidence with failed replay: %v %s", err, &output)
				}
				return
			}
			var draft signedOperationEvidence
			if err != nil || !models.DecodeUniqueJSONObject(output.Bytes(), &draft, true) || !draft.BillingClose.matches(f.policy.BillingClose) {
				t.Fatalf("did not preserve the verified billing archive: %v %s", err, &output)
			}
		})
	}
}

func fixtureReleaseBillingClose(t *testing.T, f *releaseGateFixture, scenario string) (*releaseBillingCloseArchive, []byte, billingservice.ProjectCloseEvidence) {
	t.Helper()
	f.policy.RequireAPIRevision = true
	manifest := billing.ProjectCloseManifest{Version: 2, Tenant: f.policy.Tenant, Project: f.policy.Project, Period: "2026-02", Source: billing.Native}
	historical := billingservice.ProjectCloseEvidence{ProjectCloseReport: billing.ProjectCloseReport{Tenant: manifest.Tenant,
		Project: manifest.Project, Period: manifest.Period, Source: manifest.Source, Passed: true, AsOf: f.policy.From.Add(time.Minute),
		EligibleAccounts: 3, Allocation: &billing.ProjectCloseAllocationResult{Passed: true, VerifiedAccounts: 3}}}
	for _, vendor := range []string{provider.AlibabaECS, provider.HuaweiECS, provider.TencentCVM} {
		if scenario == "missing-provider" && vendor == provider.HuaweiECS {
			continue
		}
		approval := &billing.ProjectCloseAllocationApproval{Revision: 1, PolicySHA256: strings.Repeat("a", 64)}
		digest := strings.Repeat("b", 64)
		account := billing.ProjectCloseAccount{Account: vendor, Provider: vendor, Revision: 2, ReportSHA256: digest,
			Allocation: approval, Totals: []billing.CloseControl{{Currency: "CNY", Billed: "1.25"}}}
		if scenario == "pull-evidence-replayed" || scenario == "pull-evidence-unverified" {
			account.PullEvidence = &billing.ClosePullEvidence{ObservationSHA256: strings.Repeat("c", 64), CompletionSHA256: strings.Repeat("d", 64)}
		}
		manifest.Accounts = append(manifest.Accounts, account)
		historical.Accounts = append(historical.Accounts, billing.ProjectCloseAccountResult{Account: account.Account, ApprovedAllocation: approval,
			CurrentAllocation: approval, CurrentReport: &billing.ProjectReportReference{Revision: "2", Digest: digest, Rows: 1},
			Report: &billing.CloseReport{Current: true, ReportSHA256: digest, Rows: 1, VerifiedPullEvidence: account.PullEvidence, Passed: true}})
	}
	for _, currency := range []string{"CNY", "USD"} {
		amount := "3.75"
		manifest.AllocationTotals = append(manifest.AllocationTotals, billing.ProjectCloseAllocationControl{
			Center: "platform", CloseControl: billing.CloseControl{Currency: currency, Billed: amount}})
		historical.Allocation.Totals = append(historical.Allocation.Totals, billing.ProjectCloseAllocationTotal{
			Center: "platform", ExpectedBilled: &amount, CloseCurrency: billing.CloseCurrency{Currency: currency, Billed: amount}})
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	manifestBytes = append(manifestBytes, '\n')
	historical.ManifestSHA256 = releaseSHA256(manifestBytes)
	f.policy.BillingClose = &releaseBillingClosePolicy{ManifestSHA256: historical.ManifestSHA256,
		RequirePullEvidence: scenario == "required-pull-evidence-missing" || scenario == "pull-evidence-replayed" || scenario == "pull-evidence-unverified"}
	switch scenario {
	case "wrong-archive-scope":
		historical.Project = "foreign"
	case "archive-past-window":
		historical.AsOf = f.policy.Until
	}
	reportBytes, err := json.Marshal(historical)
	if err != nil {
		t.Fatal(err)
	}
	writeReleaseFixture(t, f.root, "approved-close.json", manifestBytes)
	writeReleaseFixture(t, f.root, "observed-close.json", reportBytes)
	files := &releaseBillingCloseArchive{
		Manifest: releaseArtifact{Path: "approved-close.json", SHA256: historical.ManifestSHA256},
		Report:   releaseArtifact{Path: "observed-close.json", SHA256: releaseSHA256(reportBytes)},
	}
	live := historical
	live.AsOf = f.policy.Until.Add(time.Minute)
	switch scenario {
	case "replay-reported-drift":
		live.Passed = false
	case "manifest-digest-changed":
		live.ManifestSHA256 = strings.Repeat("c", 64)
	case "pull-evidence-unverified":
		live.Accounts[0].Report.VerifiedPullEvidence = nil
	case "allocation-revision-changed":
		live.Accounts[0].CurrentAllocation = &billing.ProjectCloseAllocationApproval{Revision: 3, PolicySHA256: strings.Repeat("a", 64)}
	case "replay-before-archive":
		live.AsOf = f.policy.From
	}
	return files, manifestBytes, live
}

func withBillingCloseEvidence(t *testing.T, files *releaseBillingCloseArchive) func([]byte) []byte {
	t.Helper()
	return func(raw []byte) []byte {
		var bundle signedOperationEvidence
		if err := json.Unmarshal(raw, &bundle); err != nil {
			t.Fatal(err)
		}
		bundle.BillingClose = files
		data, err := json.Marshal(bundle)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}
