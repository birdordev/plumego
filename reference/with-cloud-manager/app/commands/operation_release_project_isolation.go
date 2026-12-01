package commands

import (
	"crypto/sha256"
	"net/url"

	"with-cloud-manager/app/models"
)

const maxReleaseProjectIsolationReport = 64 << 10

type releaseProjectIsolationPolicy struct {
	ManifestSHA256 string `json:"manifest_sha256"`
	PeerTenant     string `json:"peer_tenant"`
	PeerProject    string `json:"peer_project"`
}

func (p releaseProjectIsolationPolicy) valid(policy operationReleasePolicy) bool {
	return policy.RequireAPIRevision && releaseIdentifier(p.PeerTenant) && releaseIdentifier(p.PeerProject) &&
		p.PeerTenant != policy.Tenant && validReleaseHex(p.ManifestSHA256, sha256.Size)
}

type releaseProjectIsolationArchive struct {
	Manifest releaseArtifact `json:"manifest"`
	Report   releaseArtifact `json:"report"`
}

func (a *releaseProjectIsolationArchive) matches(policy *releaseProjectIsolationPolicy) bool {
	if a == nil || policy == nil {
		return a == nil && policy == nil
	}
	return a.Manifest.valid() && a.Report.valid() && a.Manifest.SHA256 == policy.ManifestSHA256 &&
		a.Manifest.Path != a.Report.Path && a.Manifest.SHA256 != a.Report.SHA256
}

type releaseProjectIsolationResult struct {
	ManifestSHA256 string `json:"manifest_sha256"`
	PeerTenant     string `json:"peer_tenant"`
	PeerProject    string `json:"peer_project"`
	Issue          string `json:"issue,omitempty"`
	VerifiedProbes int    `json:"verified_probes"`
	Passed         bool   `json:"passed"`
}

func verifyReleaseProjectIsolation(archive releaseArchive, base *url.URL, policy operationReleasePolicy,
	files releaseProjectIsolationArchive) releaseProjectIsolationResult {
	approved := policy.ProjectIsolation
	result := releaseProjectIsolationResult{ManifestSHA256: approved.ManifestSHA256, PeerTenant: approved.PeerTenant, PeerProject: approved.PeerProject}
	manifestBytes, manifestOK := archive.readVerifiedWithin(files.Manifest, projectIsolationManifestLimit)
	reportBytes, reportOK := archive.readVerifiedWithin(files.Report, maxReleaseProjectIsolationReport)
	if !manifestOK || !reportOK {
		result.Issue = "project_isolation_archive_unverified"
		return result
	}
	manifest, valid := readProjectIsolationManifest(manifestBytes, base)
	if !valid || manifest.APIRevision != policy.Revision ||
		manifest.Targets[0].Tenant != policy.Tenant || manifest.Targets[0].Project != policy.Project ||
		manifest.Targets[1].Tenant != approved.PeerTenant || manifest.Targets[1].Project != approved.PeerProject {
		result.Issue = "project_isolation_manifest_mismatch"
		return result
	}
	var report projectIsolationReport
	if !models.DecodeUniqueJSONObject(reportBytes, &report, true) || report.Version != 1 || !report.Passed ||
		!matchesCapacityBase(report.APIBase, base) || report.ManifestSHA256 != approved.ManifestSHA256 ||
		report.APIRevision != policy.Revision || report.StartedAt.IsZero() || report.FinishedAt.IsZero() ||
		report.FinishedAt.Before(report.StartedAt) || report.StartedAt.Before(policy.From) || report.FinishedAt.After(policy.Until) {
		result.Issue = "project_isolation_report_mismatch"
		return result
	}
	expected := make(map[[4]string]int)
	for probe := range projectIsolationProbes(base, manifest) {
		key := [4]string{probe.scope.Tenant, probe.scope.Project, probe.check.name, probe.kind}
		expected[key] = probe.status
	}
	for _, probe := range report.Results {
		key := [4]string{probe.Tenant, probe.Project, probe.Surface, probe.Probe}
		status, exists := expected[key]
		if !exists || !probe.Passed || probe.Issue != "" || probe.Status != status || probe.APIRevision != policy.Revision {
			result.Issue = "project_isolation_probe_mismatch"
			return result
		}
		delete(expected, key)
		result.VerifiedProbes++
	}
	if len(expected) != 0 {
		result.Issue = "project_isolation_probes_missing"
		return result
	}
	result.Passed = true
	return result
}
