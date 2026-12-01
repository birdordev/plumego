package commands

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
)

func TestOperationReleaseProjectIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*projectIsolationManifest, *projectIsolationReport)
	}{
		{name: "complete"},
		{name: "wrong-peer", want: "project_isolation_manifest_mismatch", edit: func(m *projectIsolationManifest, _ *projectIsolationReport) {
			m.Targets[1].Project = "unapproved"
		}},
		{name: "wrong-build-in-manifest", want: "project_isolation_manifest_mismatch", edit: func(m *projectIsolationManifest, _ *projectIsolationReport) {
			m.APIRevision = strings.Repeat("b", 40)
		}},
		{name: "swapped-sides", want: "project_isolation_manifest_mismatch", edit: func(m *projectIsolationManifest, _ *projectIsolationReport) {
			m.Targets[0], m.Targets[1] = m.Targets[1], m.Targets[0]
		}},
		{name: "wrong-origination", want: "project_isolation_report_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.APIBase = "https://unapproved.example"
		}},
		{name: "expired", want: "project_isolation_report_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.StartedAt = r.StartedAt.Add(-time.Hour)
		}},
		{name: "after-window", want: "project_isolation_report_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.FinishedAt = r.FinishedAt.Add(time.Hour)
		}},
		{name: "missing-finish", want: "project_isolation_report_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.FinishedAt = time.Time{}
		}},
		{name: "failed-report", want: "project_isolation_report_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.Passed = false
		}},
		{name: "wrong-report-build", want: "project_isolation_report_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.APIRevision = strings.Repeat("b", 40)
		}},
		{name: "missing-probe", want: "project_isolation_probes_missing", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.Results = r.Results[:len(r.Results)-1]
		}},
		{name: "duplicate-probe", want: "project_isolation_probe_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.Results[1] = r.Results[0]
		}},
		{name: "wrong-status", want: "project_isolation_probe_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.Results[1].Status = http.StatusOK
		}},
		{name: "mixed-builds", want: "project_isolation_probe_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.Results[1].APIRevision = strings.Repeat("b", 40)
		}},
		{name: "added-scope", want: "project_isolation_probe_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			probe := r.Results[0]
			probe.Tenant = "third"
			r.Results = append(r.Results, probe)
		}},
		{name: "reported-issue", want: "project_isolation_probe_mismatch", edit: func(_ *projectIsolationManifest, r *projectIsolationReport) {
			r.Results[0].Issue = "request_failed"
		}},
		{name: "modified-report", want: "project_isolation_archive_unverified"},
		{name: "modified-manifest", want: "project_isolation_archive_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			revision := f.policy.Revision
			f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, revision) }
			server := serveReleaseFixture(t, f, nil)
			manifest, evidence := fixtureProjectIsolation(t, f.policy, server.URL+"/prefix")
			if tc.edit != nil {
				tc.edit(&manifest, &evidence)
			}
			files := archiveFixtureProjectIsolation(t, &f, manifest, evidence)
			switch tc.name {
			case "modified-report":
				writeReleaseFixture(t, f.root, files.Report.Path, []byte("private fixture error"))
			case "modified-manifest":
				writeReleaseFixture(t, f.root, files.Manifest.Path, []byte("{}"))
			}
			report, err := f.run(t, server, withFixtureIsolationEvidence(t, &files), nil)
			wantPass := tc.want == ""
			if (err == nil) != wantPass || report.Passed != wantPass || report.ProjectIsolation == nil ||
				report.ProjectIsolation.Passed != wantPass || report.ProjectIsolation.Issue != tc.want ||
				(wantPass && report.ProjectIsolation.VerifiedProbes != 48) {
				t.Fatalf("release passed=%v isolation=%+v error=%v", report.Passed, report.ProjectIsolation, err)
			}
		})
	}
}

func TestOperationReleaseRequiresApprovedProjectIsolationEvidence(t *testing.T) {
	for _, fault := range []string{"no-build-check", "same-tenant", "missing-evidence", "unpinned-manifest", "surplus-evidence", "bad-signature"} {
		t.Run(fault, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			server := serveReleaseFixture(t, f, nil)
			manifest, evidence := fixtureProjectIsolation(t, f.policy, server.URL+"/prefix")
			files := archiveFixtureProjectIsolation(t, &f, manifest, evidence)
			corruptSignature := func([]byte) {}
			switch fault {
			case "no-build-check":
				f.policy.RequireAPIRevision = false
			case "same-tenant":
				f.policy.ProjectIsolation.PeerTenant = f.policy.Tenant
			case "missing-evidence":
				files = releaseProjectIsolationArchive{}
			case "unpinned-manifest":
				files.Manifest.SHA256 = strings.Repeat("c", 64)
			case "surplus-evidence":
				f.policy.ProjectIsolation = nil
			case "bad-signature":
				corruptSignature = func(signature []byte) { signature[0] ^= 1 }
			}
			var archived *releaseProjectIsolationArchive
			if fault != "missing-evidence" {
				archived = &files
			}
			report, err := f.run(t, server, withFixtureIsolationEvidence(t, archived), corruptSignature)
			if err == nil || report.Version != 0 {
				t.Fatalf("accepted unapproved input: %v %+v", err, report.ProjectIsolation)
			}
		})
	}
}

func fixtureProjectIsolation(t *testing.T, policy operationReleasePolicy, apiBase string) (projectIsolationManifest, projectIsolationReport) {
	t.Helper()
	base, err := url.Parse(apiBase)
	if err != nil {
		t.Fatal(err)
	}
	manifest := projectIsolationManifest{Version: 1, APIBase: apiBase, APIRevision: policy.Revision, Targets: []projectIsolationScope{
		{Tenant: policy.Tenant, Project: policy.Project, Account: "primary", Region: "ap-guangzhou", Instance: "ins-a", Operation: "op-a", Batch: "batch-a", ConsoleGrant: "grant-a"},
		{Tenant: "peer", Project: "compute", Account: "primary", Region: "ap-guangzhou", Instance: "ins-b", Operation: "op-b", Batch: "batch-b", ConsoleGrant: "grant-b"},
	}}
	report := projectIsolationReport{Version: 1, APIBase: apiBase, APIRevision: policy.Revision, Passed: true,
		StartedAt: policy.From.Add(time.Minute), FinishedAt: policy.From.Add(2 * time.Minute)}
	for probe := range projectIsolationProbes(base, manifest) {
		report.add(projectIsolationResult{Tenant: probe.scope.Tenant, Project: probe.scope.Project,
			Surface: probe.check.name, Probe: probe.kind, APIRevision: policy.Revision, Status: probe.status, Passed: true})
	}
	return manifest, report
}

func archiveFixtureProjectIsolation(t *testing.T, f *releaseGateFixture, manifest projectIsolationManifest, report projectIsolationReport) releaseProjectIsolationArchive {
	t.Helper()
	archive := func(name string, content any) releaseArtifact {
		data, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		writeReleaseFixture(t, f.root, name, data)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
	}
	raw := archive("isolation-manifest.json", manifest)
	f.policy.ProjectIsolation = &releaseProjectIsolationPolicy{ManifestSHA256: raw.SHA256, PeerTenant: "peer", PeerProject: "compute"}
	report.ManifestSHA256 = raw.SHA256
	return releaseProjectIsolationArchive{Manifest: raw, Report: archive("isolation-report.json", report)}
}

func withFixtureIsolationEvidence(t *testing.T, isolation *releaseProjectIsolationArchive) func([]byte) []byte {
	t.Helper()
	return func(payload []byte) []byte {
		var bundle signedOperationEvidence
		if err := json.Unmarshal(payload, &bundle); err != nil {
			t.Fatal(err)
		}
		bundle.ProjectIsolation = isolation
		signed, err := json.Marshal(bundle)
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
}
