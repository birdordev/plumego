package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesSignedCloudPreflight(t *testing.T) {
	for _, tc := range []struct {
		name     string
		issue    string
		verified int
		edit     func(*cloudPreflightReport)
	}{
		{name: "authenticated-complete-batches", verified: 2},
		{name: "replayed-from-an-earlier-window", issue: "cloud_preflight_report_mismatch", edit: func(report *cloudPreflightReport) {
			report.StartedAt = report.StartedAt.Add(-time.Hour)
		}},
		{name: "outside-release-end", issue: "cloud_preflight_report_mismatch", edit: func(report *cloudPreflightReport) {
			report.FinishedAt = report.FinishedAt.Add(time.Hour)
		}},
		{name: "wrong-build", issue: "cloud_preflight_report_mismatch", edit: func(report *cloudPreflightReport) {
			report.BuildRevision = strings.Repeat("b", 40)
		}},
		{name: "report-for-another-manifest", issue: "cloud_preflight_report_mismatch", edit: func(report *cloudPreflightReport) {
			report.ManifestSHA256 = strings.Repeat("b", 64)
		}},
		{name: "omitted-case", issue: "cloud_preflight_report_mismatch", edit: func(report *cloudPreflightReport) {
			report.Cases = report.Cases[:1]
		}},
		{name: "wrong-region", issue: "cloud_preflight_cases_unverified", verified: 1, edit: func(report *cloudPreflightReport) {
			report.Cases[1].Region = "cn-shanghai"
		}},
		{name: "stopped-before-final-page", issue: "cloud_preflight_cases_unverified", verified: 1, edit: func(report *cloudPreflightReport) {
			report.Cases[1].Completed = false
		}},
		{name: "budget-exceeded", issue: "cloud_preflight_cases_unverified", verified: 1, edit: func(report *cloudPreflightReport) {
			report.Cases[1].Requests++
		}},
		{name: "missing-identity-read", issue: "cloud_preflight_cases_unverified", verified: 1, edit: func(report *cloudPreflightReport) {
			report.Cases[1].Requests = report.Cases[1].Pages
		}},
		{name: "minimum-not-met", issue: "cloud_preflight_cases_unverified", verified: 1, edit: func(report *cloudPreflightReport) {
			report.Cases[1].Objects = 0
		}},
		{name: "failed-run", issue: "cloud_preflight_cases_unverified", verified: 2, edit: func(report *cloudPreflightReport) {
			report.Passed = false
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudPreflightReleaseGateFixture(t, tc.edit)
			// 签名归档可以乱序，输出仍按批准策略排序。
			f.cloudPreflight[0], f.cloudPreflight[1] = f.cloudPreflight[1], f.cloudPreflight[0]
			report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.CloudPreflight) != 2 || !report.Cases[0].Passed {
				t.Fatalf("release report = %+v, error = %v", report, err)
			}
			got := report.CloudPreflight[0]
			if got.Name != "primary" || got.ManifestSHA256 != f.policy.CloudPreflight[0].ManifestSHA256 || got.Passed != passed ||
				got.VerifiedCases != tc.verified || got.Issue != tc.issue || !report.CloudPreflight[1].Passed {
				t.Fatalf("preflight verification = %+v", report.CloudPreflight)
			}
		})
	}
}

func TestOperationReleaseRejectsMissingOrUnapprovedCloudPreflight(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{"missing-archive-batch", func(f *releaseGateFixture) { f.cloudPreflight = f.cloudPreflight[:1] }},
		{"unapproved-report-batch", func(f *releaseGateFixture) { f.policy.CloudPreflight = nil }},
		{"duplicate-batch", func(f *releaseGateFixture) { f.cloudPreflight[1] = f.cloudPreflight[0] }},
		{"wrong-manifest", func(f *releaseGateFixture) { f.cloudPreflight[0].Manifest.SHA256 = strings.Repeat("b", 64) }},
		{"reused-archive-file", func(f *releaseGateFixture) { f.cloudPreflight[0].Report.Path = f.cloudPreflight[1].Report.Path }},
		{"api-revision-unpinned", func(f *releaseGateFixture) { f.policy.RequireAPIRevision = false }},
		{"rollout-preflight-without-rollout-gate", func(f *releaseGateFixture) { f.policy.RequireRolloutPreflightCoverage = true }},
		{"rollout-preflight-without-approved-batches", func(f *releaseGateFixture) {
			f.policy.RequireRolloutCoverage, f.policy.RequireRolloutPreflightCoverage = true, true
			f.policy.CloudPreflight, f.cloudPreflight = nil, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudPreflightReleaseGateFixture(t, nil)
			tc.edit(&f)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("invalid preflight evidence initiated an API request")
				w.WriteHeader(http.StatusForbidden)
			}))
			defer server.Close()
			report, err := f.run(t, server, nil, nil)
			if err == nil || report.Version != 0 {
				t.Fatalf("invalid preflight evidence produced report = %+v, error = %v", report, err)
			}
		})
	}
}

func TestOperationReleaseRejectsUnverifiedCloudPreflightFile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		data   []byte
		resign bool
	}{
		{name: "digest-mismatch", data: []byte(`{"version":1}`)},
		{name: "signed-but-oversized", data: bytes.Repeat([]byte{' '}, maxCloudPreflightReport+1), resign: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudPreflightReleaseGateFixture(t, nil)
			file := &f.cloudPreflight[0].Report
			writeReleaseFixture(t, f.root, file.Path, tc.data)
			if tc.resign {
				file.SHA256 = releaseSHA256(tc.data)
			}
			report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			if err == nil || report.Passed || len(report.CloudPreflight) != 2 || report.CloudPreflight[0].Issue != "cloud_preflight_archive_unverified" {
				t.Fatalf("unverified preflight produced report = %+v, error = %v", report, err)
			}
		})
	}
}

func newCloudPreflightReleaseGateFixture(t *testing.T, edit func(*cloudPreflightReport)) releaseGateFixture {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision = true
	revision := f.policy.Revision
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, revision) }
	minimum := 1
	cases := []cloudPreflightCase{
		{Name: "tencent", Provider: provider.TencentCVM, CredentialRef: "private-tc", ExpectedIdentity: "100000000001",
			Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
		{Name: "alibaba", Provider: provider.AlibabaECS, CredentialRef: "private-ali", ExpectedIdentity: "100000000002",
			Region: "cn-hangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 3},
		{Name: "huawei", Provider: provider.HuaweiECS, CredentialRef: "private-hw", ExpectedIdentity: preflightFixtureDomain + ":" + preflightFixtureProject,
			Region: "cn-north-4", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
	}
	legacy := preflightFixtureProfiles(t)
	getenv := preflightControllerProfiles(t, map[string]string{"private-tc": legacy("CLOUD_MANAGER_TENCENT_PROFILE"),
		"private-ali": legacy("CLOUD_MANAGER_ALIBABA_PROFILE"), "private-hw": legacy("CLOUD_MANAGER_HUAWEI_PROFILE")})
	for _, batch := range []struct {
		name  string
		cases []cloudPreflightCase
		edit  func(*cloudPreflightReport)
	}{{"primary", cases[:2], edit}, {"secondary", cases[2:], nil}} {
		manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 2, Cases: batch.cases})
		report, err := runCloudPreflightFixture(t, 2, batch.cases, getenv, preflightFixtureTransport(t, "", nil))
		if err != nil || !report.Passed {
			t.Fatalf("preflight fixture did not pass: %+v, %v", report, err)
		}
		report.BuildRevision, report.StartedAt, report.FinishedAt = revision, f.policy.From, f.policy.From.Add(time.Second)
		if batch.edit != nil {
			batch.edit(&report)
		}
		manifestFile, reportFile := batch.name+"-manifest.json", batch.name+"-report.json"
		data := marshalReleasePreflightFixture(t, report)
		writeReleaseFixture(t, f.root, manifestFile, manifest)
		writeReleaseFixture(t, f.root, reportFile, data)
		f.policy.CloudPreflight = append(f.policy.CloudPreflight, releaseCloudPreflightPolicy{batch.name, releaseSHA256(manifest)})
		f.cloudPreflight = append(f.cloudPreflight, releaseCloudPreflightArchive{Name: batch.name,
			Manifest: releaseArtifact{Path: manifestFile, SHA256: releaseSHA256(manifest)},
			Report:   releaseArtifact{Path: reportFile, SHA256: releaseSHA256(data)}})
	}
	return f
}

func marshalReleasePreflightFixture(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
