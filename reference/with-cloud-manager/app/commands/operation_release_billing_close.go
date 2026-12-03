package commands

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/provider"
)

type releaseBillingClosePolicy struct {
	ManifestSHA256      string `json:"manifest_sha256"`
	RequirePullEvidence bool   `json:"require_pull_evidence,omitempty"`
}

func (p *releaseBillingClosePolicy) valid(requireAPIRevision bool) bool {
	return p == nil || (requireAPIRevision && validReleaseHex(p.ManifestSHA256, sha256.Size))
}

type releaseBillingCloseArchive struct {
	Manifest releaseArtifact `json:"manifest"`
	Report   releaseArtifact `json:"report"`
}

func (a *releaseBillingCloseArchive) matches(p *releaseBillingClosePolicy) bool {
	if a == nil || p == nil {
		return a == nil && p == nil
	}
	var refs releaseProofRefs
	return a.Manifest.SHA256 == p.ManifestSHA256 && refs.add(a.Manifest) && refs.add(a.Report)
}

type releaseBillingCloseResult struct {
	ManifestSHA256   string     `json:"manifest_sha256"`
	Period           string     `json:"period,omitempty"`
	Source           string     `json:"source,omitempty"`
	Accounts         int        `json:"accounts,omitempty"`
	AllocationTotals int        `json:"allocation_totals,omitempty"`
	ArchivedAsOf     *time.Time `json:"archived_as_of,omitempty"`
	LiveAsOf         *time.Time `json:"live_as_of,omitempty"`
	Issue            string     `json:"issue,omitempty"`
	Passed           bool       `json:"passed"`
}

func verifyReleaseBillingClose(ctx context.Context, archive releaseArchive, project *url.URL, policy operationReleasePolicy,
	files releaseBillingCloseArchive, token string, transport http.RoundTripper,
) releaseBillingCloseResult {
	result := releaseBillingCloseResult{ManifestSHA256: files.Manifest.SHA256}
	approved, manifestOK := archive.readVerifiedWithin(files.Manifest, billingservice.ProjectCloseManifestLimit)
	snapshot, reportOK := archive.readVerifiedWithin(files.Report, maxReleaseArtifact)
	if !manifestOK || !reportOK {
		result.Issue = "billing_close_archive_unverified"
		return result
	}
	var manifest billing.ProjectCloseManifest
	if billingservice.DecodeCloseManifest(approved, &manifest) != nil || !validReleaseBillingCloseManifest(policy, manifest) {
		result.Issue = "billing_close_manifest_mismatch"
		return result
	}
	result.Period, result.Source = manifest.Period, manifest.Source
	var historical billingservice.ProjectCloseEvidence
	if !models.DecodeUniqueJSONObject(snapshot, &historical, true) || !validReleaseBillingCloseSnapshot(historical, manifest, files.Manifest.SHA256) ||
		historical.AsOf.Before(policy.From) || !historical.AsOf.Before(policy.Until) {
		result.Issue = "billing_close_archive_mismatch"
		return result
	}
	result.ArchivedAsOf = &historical.AsOf
	plan := projecthttp.Request{Target: project.JoinPath("billing", "close-verification"), Method: http.MethodPost,
		Status: http.StatusOK, Body: approved, ResponseLimit: maxReleaseArtifact, Timeout: 20 * time.Second}
	var liveRaw json.RawMessage
	var live billingservice.ProjectCloseEvidence
	if !readReleaseRequest(ctx, plan, token, transport, &liveRaw) || !models.DecodeUniqueJSONObject(liveRaw, &live, true) {
		result.Issue = "billing_close_live_unverified"
		return result
	}
	if !validReleaseBillingCloseSnapshot(live, manifest, files.Manifest.SHA256) || live.AsOf.Before(historical.AsOf) {
		result.Issue = "billing_close_live_mismatch"
		return result
	}
	result.LiveAsOf = &live.AsOf
	current := live.ProjectCloseReport
	archived := historical.ProjectCloseReport
	current.AsOf, archived.AsOf = time.Time{}, time.Time{}
	if !reflect.DeepEqual(current, archived) {
		result.Issue = "billing_close_live_mismatch"
		return result
	}
	result.Accounts, result.AllocationTotals = live.EligibleAccounts, len(live.Allocation.Totals)
	result.Passed = true
	return result
}

func validReleaseBillingCloseManifest(policy operationReleasePolicy, manifest billing.ProjectCloseManifest) bool {
	if manifest.Version != 2 || manifest.Tenant != policy.Tenant || manifest.Project != policy.Project || len(manifest.AllocationTotals) == 0 {
		return false
	}
	providers := make(map[string]bool, 3)
	for _, account := range manifest.Accounts {
		switch account.Provider {
		case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
			providers[account.Provider] = true
		default:
			return false
		}
		if policy.BillingClose.RequirePullEvidence && account.PullEvidence == nil {
			return false
		}
	}
	return len(providers) == 3
}

func validReleaseBillingCloseSnapshot(evidence billingservice.ProjectCloseEvidence, manifest billing.ProjectCloseManifest, digest string) bool {
	if !evidence.Passed || evidence.ManifestSHA256 != digest || evidence.AsOf.IsZero() ||
		evidence.Tenant != manifest.Tenant || evidence.Project != manifest.Project ||
		evidence.Period != manifest.Period || evidence.Source != manifest.Source ||
		evidence.EligibleAccounts != len(manifest.Accounts) || len(evidence.Accounts) != len(manifest.Accounts) ||
		evidence.Allocation == nil || !evidence.Allocation.Passed || evidence.Allocation.VerifiedAccounts != len(manifest.Accounts) ||
		len(evidence.Allocation.Totals) != len(manifest.AllocationTotals) {
		return false
	}
	accounts := make(map[string]billing.ProjectCloseAccount, len(manifest.Accounts))
	for _, approved := range manifest.Accounts {
		accounts[approved.Account] = approved
	}
	for _, account := range evidence.Accounts {
		approved, found := accounts[account.Account]
		if !found || !verifiedCloseAccount(account, approved) {
			return false
		}
		delete(accounts, account.Account)
	}
	return len(accounts) == 0
}

func verifiedCloseAccount(account billing.ProjectCloseAccountResult, approved billing.ProjectCloseAccount) bool {
	return account.Issue == "" && account.CurrentReport != nil && account.CurrentReport.Revision == strconv.FormatInt(approved.Revision, 10) &&
		account.CurrentReport.Digest == approved.ReportSHA256 && account.Report != nil && account.Report.Current && account.Report.Passed &&
		account.Report.ReportSHA256 == approved.ReportSHA256 && account.Report.Rows == account.CurrentReport.Rows &&
		reflect.DeepEqual(account.Report.VerifiedPullEvidence, approved.PullEvidence) &&
		approved.Allocation != nil && reflect.DeepEqual(account.ApprovedAllocation, approved.Allocation) &&
		reflect.DeepEqual(account.CurrentAllocation, approved.Allocation)
}
