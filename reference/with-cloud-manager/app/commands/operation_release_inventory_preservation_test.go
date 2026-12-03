package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseRecomputesInventoryPreservation(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
	}{
		{name: "complete"},
		{name: "wrong-provider", issue: "inventory_preservation_manifest_mismatch"},
		{name: "wrong-build", issue: "inventory_preservation_report_mismatch"},
		{name: "wrong-baseline", issue: "inventory_preservation_report_mismatch"},
		{name: "out-of-window", issue: "inventory_preservation_report_mismatch"},
		{name: "reused-failure", issue: "inventory_preservation_fault_coverage_mismatch"},
		{name: "wrong-scope", issue: "inventory_preservation_fault_coverage_mismatch"},
		{name: "overlapping-faults", issue: "inventory_preservation_fault_coverage_mismatch"},
		{name: "tampered-fault-evidence", issue: "inventory_preservation_fault_archive_unverified"},
		{name: "scans-before-recovery", issue: "inventory_preservation_scans_before_recovery"},
		{name: "removed-then-restored", issue: "inventory_preservation_asset_unverified"},
		{name: "replaced-discovery", issue: "inventory_preservation_asset_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
			archive := fixtureInventoryPreservation(t, &f, tc.name)
			report, err := f.run(t, serveReleaseFixture(t, f, nil), withInventoryPreservationEvidence(t, archive), nil)
			result := report.InventoryPreservation
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || result == nil || result.Passed != passed || result.Issue != tc.issue ||
				(passed && (result.VerifiedAssets != 4 || result.VerifiedFaults != 9)) {
				t.Fatalf("release passed=%v preservation=%+v err=%v", report.Passed, result, err)
			}
		})
	}
}

func TestOperationReleaseRequiresApprovedInventoryPreservationEvidence(t *testing.T) {
	for _, fault := range []string{"missing", "unapproved", "unpinned", "wrong-digest", "reused-artifact", "no-api-revision", "wrong-signature"} {
		t.Run(fault, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			archive := fixtureInventoryPreservation(t, &f, "")
			var corruptSignature func([]byte)
			switch fault {
			case "missing":
				archive = nil
			case "unapproved":
				f.policy.InventoryPreservation = nil
			case "unpinned":
				f.policy.InventoryPreservation.ManifestSHA256 = ""
			case "wrong-digest":
				archive.Manifest.SHA256 = strings.Repeat("b", 64)
			case "reused-artifact":
				archive.Faults[0].RawResult = archive.Faults[1].RawResult
			case "no-api-revision":
				f.policy.RequireAPIRevision = false
			case "wrong-signature":
				corruptSignature = func(sig []byte) { sig[0] ^= 1 }
			}
			report, err := f.run(t, serveReleaseFixture(t, f, nil), withInventoryPreservationEvidence(t, archive), corruptSignature)
			if err == nil || report.Version != 0 {
				t.Fatalf("release accepted %s evidence: %+v %v", fault, report, err)
			}
		})
	}
}

func TestPrepareReleaseEvidenceRecomputesInventoryPreservation(t *testing.T) {
	for _, scenario := range []string{"complete", "removed-then-restored"} {
		t.Run(scenario, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
			files := fixtureInventoryPreservation(t, &f, scenario)
			server := serveReleaseFixture(t, f, nil)
			f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", strings.Repeat("a", 64)
			policyFile := writeReleaseFixture(t, t.TempDir(), "policy.json", inventoryPreservationFixtureJSON(t, f.policy))
			var output bytes.Buffer
			selection := signedOperationEvidence{Version: 1, Cases: f.records, InventoryPreservation: files}
			err := runReleaseSelection(t, server, f.root, policyFile, selection, &output)
			if scenario == "removed-then-restored" {
				if err == nil || !strings.Contains(err.Error(), "inventory_preservation_asset_unverified") || output.Len() != 0 {
					t.Fatalf("prepared invalid archive: %v %s", err, &output)
				}
				return
			}
			var draft signedOperationEvidence
			if err != nil || !models.DecodeUniqueJSONObject(output.Bytes(), &draft, true) ||
				!draft.InventoryPreservation.matches(f.policy.InventoryPreservation) {
				t.Fatalf("did not prepare complete inventory evidence: %v %s", err, &output)
			}
		})
	}
}

func fixtureInventoryPreservation(t *testing.T, f *releaseGateFixture, scenario string) *releaseInventoryPreservationArchive {
	t.Helper()
	assets := []inventory.PreservationAsset{
		{Name: "tencent-first", Provider: provider.TencentCVM, Account: "tc", Region: "ap-guangzhou", Kind: provider.Instance, AssetID: "first"},
		{Name: "tencent-second", Provider: provider.TencentCVM, Account: "tc", Region: "ap-guangzhou", Kind: provider.Instance, AssetID: "second"},
		{Name: "alibaba", Provider: provider.AlibabaECS, Account: "ali", Region: "cn-hangzhou", Kind: provider.Instance, AssetID: "third"},
		{Name: "huawei", Provider: provider.HuaweiECS, Account: "hw", Region: "cn-north-4", Kind: provider.Instance, AssetID: "fourth"},
	}
	if scenario == "wrong-provider" {
		assets[3].Provider = "aws-ec2"
	}
	manifest := inventoryPreservationManifest{Version: 1, Tenant: f.policy.Tenant, Project: f.policy.Project, Assets: assets}
	archive := func(name string, data []byte) releaseArtifact {
		writeReleaseFixture(t, f.root, name, data)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
	}
	manifestBytes := inventoryPreservationFixtureJSON(t, manifest)
	files := &releaseInventoryPreservationArchive{Manifest: archive("inventory-sentinels.json", manifestBytes)}
	f.policy.InventoryPreservation = &releaseInventoryPreservationPolicy{ManifestSHA256: files.Manifest.SHA256}
	baselineAt := f.policy.From.Add(time.Minute)
	verifiedAt := baselineAt.Add(20 * time.Minute)
	baseline := inventoryPreservationReport{Version: 1, Phase: "baseline", Tenant: manifest.Tenant, Project: manifest.Project,
		BuildRevision: f.policy.Revision, ManifestSHA256: releaseSHA256(bytes.TrimSpace(manifestBytes)), AsOf: baselineAt, ThresholdMet: true}
	verification := baseline
	verification.Phase, verification.AsOf = "verification", verifiedAt
	previousStart := verifiedAt.Add(-5 * time.Minute)
	previousDone, latestStart, latestDone := previousStart.Add(time.Minute), previousStart.Add(2*time.Minute), previousStart.Add(3*time.Minute)
	for _, asset := range assets {
		observation := inventory.PreservationObservation{Name: asset.Name, Current: true, Generation: 3, CredentialRevision: 1,
			ScopeSHA256: releaseSHA256([]byte(asset.Name)), RemovedSHA256: releaseSHA256(nil)}
		switch asset.Account {
		case "tc":
			observation.ScopeID = 1
		case "ali":
			observation.ScopeID = 2
		case "hw":
			observation.ScopeID = 3
		}
		baseline.Findings = append(baseline.Findings, inventoryPreservationFinding{PreservationObservation: observation, State: "baseline_observed"})
		observation.Generation = 10
		observation.PreviousStarted, observation.PreviousCompleted = &previousStart, &previousDone
		observation.LatestStarted, observation.LatestCompleted = &latestStart, &latestDone
		verification.Findings = append(verification.Findings, inventoryPreservationFinding{PreservationObservation: observation, State: "preserved"})
	}
	files.Baseline = archive("inventory-baseline.json", inventoryPreservationFixtureJSON(t, baseline))
	verification.BaselineSHA256 = files.Baseline.SHA256
	switch scenario {
	case "wrong-build":
		verification.BuildRevision = strings.Repeat("b", 40)
	case "wrong-baseline":
		verification.BaselineSHA256 = releaseSHA256(nil)
	case "out-of-window":
		verification.AsOf = f.policy.Until.Add(time.Second)
	case "removed-then-restored":
		verification.Findings[0].RemovedCount++
	case "replaced-discovery":
		verification.Findings[2].ScopeSHA256 = releaseSHA256([]byte("recreated"))
	}
	files.Verification = archive("inventory-verification.json", inventoryPreservationFixtureJSON(t, verification))
	for _, asset := range []inventory.PreservationAsset{assets[0], assets[2], assets[3]} {
		for i, failure := range []string{preservationPaginationFailure, preservationPermissionFailure, preservationThrottleFailure} {
			start := baselineAt.Add(time.Duration(1+2*i) * time.Minute)
			name := asset.Name + "-" + failure
			files.Faults = append(files.Faults, releaseInventoryPreservationFault{Provider: asset.Provider, Account: asset.Account,
				Region: asset.Region, Kind: asset.Kind, Failure: failure, ObservedAt: start, RecoveredAt: start.Add(time.Minute),
				RawResult: archive(name+".log", []byte(name))})
		}
	}
	switch scenario {
	case "reused-failure":
		files.Faults[1].Failure = files.Faults[0].Failure
	case "wrong-scope":
		files.Faults[1].Account = "outside-approved-scope"
	case "overlapping-faults":
		files.Faults[1].ObservedAt = files.Faults[0].ObservedAt
	case "tampered-fault-evidence":
		writeReleaseFixture(t, f.root, files.Faults[1].RawResult.Path, []byte("private fixture error"))
	case "scans-before-recovery":
		files.Faults[2].RecoveredAt = previousStart
	}
	return files
}

func inventoryPreservationFixtureJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func withInventoryPreservationEvidence(t *testing.T, files *releaseInventoryPreservationArchive) func([]byte) []byte {
	t.Helper()
	return func(payload []byte) []byte {
		var evidence signedOperationEvidence
		if err := json.Unmarshal(payload, &evidence); err != nil {
			t.Fatal(err)
		}
		evidence.InventoryPreservation = files
		return inventoryPreservationFixtureJSON(t, evidence)
	}
}
