package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAcceptancePrepareReleaseEvidenceSignsThreeCloudLifecycleDraft(t *testing.T) {
	f := newInstanceLifecycleFixture(t)
	server := f.server(t)
	key, policyPath, policyDigest := prepareReleaseFixturePolicy(t, f, server)
	selection := releaseLifecycleSelection(f.records)
	slices.Reverse(selection.Cases)
	var draft bytes.Buffer
	if err := runReleaseSelection(t, server, f.root, policyPath, selection, &draft); err != nil {
		t.Fatal(err)
	}
	var bundle signedOperationEvidence
	if err := json.Unmarshal(draft.Bytes(), &bundle); err != nil || bundle.PolicySHA256 != policyDigest || len(bundle.Cases) != len(f.records) {
		t.Fatalf("incomplete release draft: %v", err)
	}
	for i, record := range bundle.Cases {
		got := marshalReleasePreflightFixture(t, record)
		want := marshalReleasePreflightFixture(t, f.records[i])
		if !bytes.Equal(got, want) {
			t.Fatalf("draft does not match approved case %d", i)
		}
	}
	verify := func(signature []byte) (operationReleaseReport, error) {
		var raw bytes.Buffer
		args := []string{"verify-release", "lab", "compute", "--policy", policyPath, "--artifacts", f.root,
			"--signature", writeReleaseFixture(t, t.TempDir(), "signature", signature)}
		err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken, bytes.NewReader(draft.Bytes()), &raw, server.Client().Transport)
		var report operationReleaseReport
		if raw.Len() != 0 {
			if decodeErr := json.Unmarshal(raw.Bytes(), &report); decodeErr != nil {
				t.Fatal(decodeErr)
			}
		}
		return report, err
	}
	if report, err := verify(make([]byte, ed25519.SignatureSize)); err == nil || report.Passed || len(report.Cases) != 0 {
		t.Fatal("an unsigned draft was treated as an approved release")
	}
	signature := ed25519.Sign(key, draft.Bytes())
	if report, err := verify(signature); err != nil || !report.Passed || len(report.InstanceLifecycles) != 3 {
		t.Fatalf("exact signed draft did not pass: %+v %v", report.InstanceLifecycles, err)
	}
	writeReleaseFixture(t, f.root, f.records[0].RawResult.Path, []byte("altered after review"))
	if report, err := verify(signature); err == nil || report.Passed || len(report.Cases) != len(f.records) || !slices.Contains(report.Cases[0].Issues, "raw_result_unverified") {
		t.Fatal("the independent verifier accepted a replaced original")
	}
}

func TestPrepareReleaseEvidenceRejectsInvalidSelectionAndUnverifiedLedger(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*testing.T, *instanceLifecycleFixture, *signedOperationEvidence)
	}{
		{name: "changed-policy", issue: "does not match", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.PolicySHA256 = strings.Repeat("e", 64)
		}},
		{name: "missing-counters", issue: "is invalid", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.Cases[0].Failures.DuplicateEffects = nil
		}},
		{name: "nonzero-failure", issue: "duplicate_effects", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.Cases[0].Failures.DuplicateEffects = new(uint64(1))
		}},
		{name: "supplied-version-differs", issue: "does not match", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.Cases[0].ProviderAPIVersion = "v-other"
		}},
		{name: "wrong-asset-assertion", issue: "operation_unverified", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.Cases[0].AssetID = "incorrect"
		}},
		{name: "wrong-digest-assertion", issue: "raw_result_unverified", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.Cases[0].RawResult.SHA256 = strings.Repeat("d", 64)
		}},
		{name: "symlink-outside-archive", issue: "raw_result_unverified", edit: func(t *testing.T, f *instanceLifecycleFixture, draft *signedOperationEvidence) {
			outside := writeReleaseFixture(t, t.TempDir(), "original", []byte("external source"))
			if err := os.Symlink(outside, filepath.Join(f.root, "outside")); err != nil {
				t.Fatal(err)
			}
			draft.Cases[0].RawResult.Path = "outside"
		}},
		{name: "original-reused", issue: "reuses artifacts", edit: func(_ *testing.T, _ *instanceLifecycleFixture, draft *signedOperationEvidence) {
			draft.Cases[0].RawResult = draft.Cases[1].RawResult
		}},
		{name: "unrelated-volume", issue: "instance_lifecycle_target_mismatch", edit: func(_ *testing.T, f *instanceLifecycleFixture, _ *signedOperationEvidence) {
			f.ledger[1].VolumeID = "another-volume"
		}},
		{name: "operation-pending", issue: "operation_unverified", edit: func(_ *testing.T, f *instanceLifecycleFixture, _ *signedOperationEvidence) {
			f.ledger[0].Status = "observing"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstanceLifecycleFixture(t)
			selection := releaseLifecycleSelection(f.records)
			tc.edit(t, &f, &selection)
			server := f.server(t)
			_, policyPath, _ := prepareReleaseFixturePolicy(t, f, server)
			var draft bytes.Buffer
			err := runReleaseSelection(t, server, f.root, policyPath, selection, &draft)
			if err == nil || !strings.Contains(err.Error(), tc.issue) || draft.Len() != 0 || strings.Contains(err.Error(), releaseFixtureToken) {
				t.Fatalf("wanted %s with empty draft, got %v (%d bytes)", tc.issue, err, draft.Len())
			}
		})
	}
}

func releaseLifecycleSelection(records []operationEvidenceRecord) signedOperationEvidence {
	selection := signedOperationEvidence{Version: 1, Cases: slices.Clone(records)}
	for i := range selection.Cases {
		record := &selection.Cases[i]
		record.AssetID, record.ProviderRequestID = "", ""
		record.LoadProfile.SHA256, record.RawResult.SHA256, record.Rollback.SHA256 = "", "", ""
	}
	return selection
}

func prepareReleaseFixturePolicy(t *testing.T, f instanceLifecycleFixture, server *httptest.Server) (ed25519.PrivateKey, string, string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", hex.EncodeToString(public)
	policy := marshalReleasePreflightFixture(t, f.policy)
	return private, writeReleaseFixture(t, t.TempDir(), "policy", policy), releaseSHA256(policy)
}

func runReleaseSelection(t *testing.T, server *httptest.Server, root, policyPath string, selection signedOperationEvidence, output *bytes.Buffer) error {
	t.Helper()
	args := []string{"prepare-release-evidence", "lab", "compute", "--policy", policyPath, "--artifacts", root}
	return RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken,
		bytes.NewReader(marshalReleasePreflightFixture(t, selection)), output, server.Client().Transport)
}
