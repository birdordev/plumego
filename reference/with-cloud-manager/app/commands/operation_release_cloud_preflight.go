package commands

import (
	"crypto/sha256"
	"slices"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const maxCloudPreflightReport = 256 << 10

type releaseCloudPreflightPolicy struct {
	Name           string `json:"name"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type releaseCloudPreflightArchive struct {
	Name     string          `json:"name"`
	Manifest releaseArtifact `json:"manifest"`
	Report   releaseArtifact `json:"report"`
}

type releaseCloudPreflightResult struct {
	Name             string `json:"name"`
	ManifestSHA256   string `json:"manifest_sha256"`
	VerifiedCases    int    `json:"verified_cases"`
	Issue            string `json:"issue,omitempty"`
	Passed           bool   `json:"passed"`
	BindingsVerified *bool  `json:"account_bindings_verified,omitempty"`
}

type releasePreflightScope struct {
	provider, account, region string
	kind                      provider.Kind
}

func validReleaseCloudPreflightPolicy(policy operationReleasePolicy) bool {
	if len(policy.CloudPreflight) > maximumReleaseCases || (len(policy.CloudPreflight) != 0 && !policy.RequireAPIRevision) ||
		(policy.RequireRolloutPreflightCoverage && (!policy.RequireRolloutCoverage || len(policy.CloudPreflight) == 0)) {
		return false
	}
	names := make(map[string]bool, len(policy.CloudPreflight))
	digests := make(map[string]bool, len(policy.CloudPreflight))
	for _, batch := range policy.CloudPreflight {
		if !releaseIdentifier(batch.Name) || !validReleaseHex(batch.ManifestSHA256, sha256.Size) ||
			names[batch.Name] || digests[batch.ManifestSHA256] {
			return false
		}
		names[batch.Name], digests[batch.ManifestSHA256] = true, true
	}
	return true
}

func validReleaseCloudPreflightArchive(approved []releaseCloudPreflightPolicy, archived []releaseCloudPreflightArchive) bool {
	if len(approved) != len(archived) {
		return false
	}
	manifests := make(map[string]string, len(approved))
	for _, batch := range approved {
		manifests[batch.Name] = batch.ManifestSHA256
	}
	paths := make(map[string]bool, 2*len(archived))
	for _, batch := range archived {
		if !batch.Manifest.valid() || !batch.Report.valid() || manifests[batch.Name] != batch.Manifest.SHA256 ||
			batch.Manifest.Path == batch.Report.Path || paths[batch.Manifest.Path] || paths[batch.Report.Path] {
			return false
		}
		paths[batch.Manifest.Path], paths[batch.Report.Path] = true, true
		delete(manifests, batch.Name)
	}
	return true
}

func verifyReleaseCloudPreflight(archive releaseArchive, policy operationReleasePolicy, approved releaseCloudPreflightPolicy,
	files releaseCloudPreflightArchive, currentRollout func() *operations.ProjectRolloutSnapshot,
	covered map[releasePreflightScope]bool) releaseCloudPreflightResult {
	result := releaseCloudPreflightResult{Name: approved.Name, ManifestSHA256: approved.ManifestSHA256}
	manifestBytes, manifestOK := archive.readVerifiedWithin(files.Manifest, maxCloudPreflightManifest)
	reportBytes, reportOK := archive.readVerifiedWithin(files.Report, maxCloudPreflightReport)
	if !manifestOK || !reportOK {
		result.Issue = "cloud_preflight_archive_unverified"
		return result
	}
	manifest, err := readCloudPreflightManifest(manifestBytes)
	if err != nil {
		result.Issue = "cloud_preflight_manifest_invalid"
		return result
	}
	if manifest.Version == 3 && (manifest.Tenant != policy.Tenant || manifest.Project != policy.Project) {
		result.Issue = "cloud_preflight_manifest_scope_mismatch"
		return result
	}
	var report cloudPreflightReport
	if !models.DecodeUniqueJSONObject(reportBytes, &report, true) || report.Version != 1 || report.ManifestSHA256 != approved.ManifestSHA256 ||
		report.BuildRevision != policy.Revision || len(report.Cases) != len(manifest.Cases) || report.StartedAt.IsZero() ||
		report.StartedAt.Before(policy.From) || !report.StartedAt.Before(policy.Until) || report.FinishedAt.Before(report.StartedAt) ||
		report.FinishedAt.After(policy.Until) || (manifest.Version < 3 && (report.Binding != nil || report.BindingIssue != "")) {
		result.Issue = "cloud_preflight_report_mismatch"
		return result
	}
	for i, entry := range manifest.Cases {
		if cloudPreflightCaseVerified(entry, report.Cases[i]) {
			result.VerifiedCases++
		}
	}
	result.Passed = report.Passed && result.VerifiedCases == len(manifest.Cases)
	if !result.Passed {
		result.Issue = "cloud_preflight_cases_unverified"
	} else if manifest.Version == 3 {
		snapshot := currentRollout()
		requireFingerprint := covered != nil || slices.ContainsFunc(manifest.Cases, func(entry cloudPreflightCase) bool {
			return entry.Provider == provider.KubernetesSite || entry.MismatchedCredentialCase != ""
		})
		verified := report.BindingIssue == "" && verifyPreflightProjectBinding(manifest, report.Binding, snapshot, requireFingerprint)
		result.BindingsVerified = &verified
		result.Passed = verified
		if !verified {
			result.Issue = "cloud_preflight_account_bindings_unverified"
		} else if !cloudPreflightProfileRevisionsMatch(manifest, report) {
			result.Issue = "cloud_preflight_profile_revisions_unverified"
			result.Passed = false
		} else if covered != nil {
			if thawedAt := snapshot.Recovery.ThawedAt; !thawedAt.IsZero() && !report.StartedAt.After(thawedAt) {
				result.Issue = "cloud_preflight_before_recovery_thaw"
				result.Passed = false
				return result
			}
			if binding := report.Binding.Recovery; binding == nil || binding.Frozen || !binding.Equal(*snapshot.Recovery) {
				result.Issue = "cloud_preflight_recovery_binding_unverified"
				result.Passed = false
				return result
			}
			for _, entry := range manifest.Cases {
				covered[releasePreflightScope{entry.Provider, entry.Account, entry.Region, entry.Kind}] = true
			}
		}
	}
	return result
}

func cloudPreflightProfileRevisionsMatch(manifest cloudPreflightManifest, report cloudPreflightReport) bool {
	for index, entry := range manifest.Cases {
		if releaseRequiresPreflightProfileRevision(entry.Provider) && report.Cases[index].ProfileRevision != report.Binding.Revisions[entry.Account] {
			return false
		}
	}
	return true
}

func verifyPreflightProjectBinding(manifest cloudPreflightManifest, binding *cloudPreflightProjectBinding,
	snapshot *operations.ProjectRolloutSnapshot, requireFingerprint bool) bool {
	if binding == nil || binding.Tenant != manifest.Tenant || binding.Project != manifest.Project || len(binding.Revisions) != len(manifest.accounts()) {
		return false
	}
	for _, entry := range manifest.Cases {
		if binding.Revisions[entry.Account] <= 0 {
			return false
		}
	}
	if snapshot == nil {
		return false
	}
	accounts := make(map[string]operations.AccountRollout, len(snapshot.Accounts))
	checkFingerprint := requireFingerprint
	for _, account := range snapshot.Accounts {
		accounts[account.Account] = account
		checkFingerprint = checkFingerprint || account.BindingFingerprint != ""
	}
	for _, entry := range manifest.Cases {
		current := accounts[entry.Account]
		if current.Provider != entry.Provider || current.CredentialRevision != binding.Revisions[entry.Account] {
			return false
		}
		if checkFingerprint {
			expected := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}
			if current.BindingFingerprint != expected.Fingerprint() {
				return false
			}
		}
	}
	return true
}

func cloudPreflightCaseVerified(expected cloudPreflightCase, actual cloudPreflightResult) bool {
	if expected.Kubernetes != nil && (actual.Pages != 1 || actual.Objects != 1) {
		return false
	}
	rejection := actual.CredentialRejection
	if expected.MismatchedCredentialCase == "" {
		if rejection != nil {
			return false
		}
	} else if rejection == nil || rejection.CredentialCase != expected.MismatchedCredentialCase ||
		rejection.IdentityRequests != 1 || !rejection.Passed || rejection.Issue != "" {
		return false
	}
	return actual.Name == expected.Name && actual.Provider == expected.Provider && actual.Region == expected.Region && actual.Kind == expected.Kind &&
		kubernetesSitePreflightVerified(expected.Kubernetes, actual.Kubernetes) &&
		actual.Completed && actual.Passed && actual.Issue == "" && actual.MinimumObjects == *expected.MinimumObjects &&
		actual.MaxRequests == expected.MaxRequests && actual.Requests <= expected.MaxRequests && actual.Pages > 0 && actual.Pages < actual.Requests &&
		actual.Objects >= *expected.MinimumObjects && actual.Objects <= min(maxPreflightObjects, actual.Pages*provider.MaxPageObjects)
}
