package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestAcceptanceReleaseRequiresAllThreeLifecycleProviderWitnesses(t *testing.T) {
	for _, variant := range []string{"valid", "one-invalid-signature", "one-missing-signature"} {
		t.Run(variant, func(t *testing.T) {
			f := newInstanceLifecycleFixture(t)
			f.policy.RequireInstanceLifecycleProviderWitness = true
			observers := make([]ed25519.PrivateKey, 0, len(f.policy.InstanceLifecycles))
			for i := range f.policy.InstanceLifecycles {
				observers = append(observers, approveLifecycleWitness(t, &f, i*8+4))
			}
			server := f.server(t)
			reviewer, policyPath, digest := prepareReleaseFixturePolicy(t, f, server)
			for i, observer := range observers {
				if i == 2 && variant == "one-missing-signature" {
					continue
				}
				if i == 2 && variant == "one-invalid-signature" {
					observer = observers[0]
				}
				archiveLifecycleProviderWitness(t, f, i*8, server, policyPath, digest, observer)
			}
			selection := signedOperationEvidence{Version: 1, PolicySHA256: digest, Cases: f.records}
			var draft bytes.Buffer
			wantPass := variant == "valid"
			if prepErr := runReleaseSelection(t, server, f.root, policyPath, selection, &draft); (prepErr == nil) != wantPass || (draft.Len() > 0) != wantPass {
				t.Fatalf("unexpected evidence preparation result: %v %s", prepErr, &draft)
			}
			bundle := draft.Bytes()
			if !wantPass {
				bundle = marshalReleasePreflightFixture(t, selection)
			}
			signature := writeReleaseFixture(t, f.root, "reviewer.sig", ed25519.Sign(reviewer, bundle))
			args := []string{"verify-release", "lab", "compute", "--policy", policyPath, "--signature", signature, "--artifacts", f.root}
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken, bytes.NewReader(bundle), &output, server.Client().Transport)
			if variant == "one-missing-signature" {
				if err == nil || output.Len() != 0 {
					t.Fatalf("incomplete bundle reached online verification: %v %s", err, &output)
				}
				return
			}
			var report operationReleaseReport
			if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
				t.Fatalf("expected a release report: %v %v", err, decodeErr)
			}
			if len(report.InstanceLifecycles) != 3 || len(report.Cases) != 24 || report.Passed != wantPass || (err == nil) != wantPass {
				t.Fatalf("unexpected joint release result: %+v %v", report.InstanceLifecycles, err)
			}
			for i, result := range report.InstanceLifecycles {
				witnessCase := f.policy.InstanceLifecycles[i].Cases[4]
				if i == 2 && !wantPass {
					if result.Passed || result.FailedCase != witnessCase || result.ProviderWitnessCase != "" ||
						!slices.Contains(report.Cases[20].Issues, "receipt_loss_witness_signature_unverified") {
						t.Fatalf("invalid provider signature was accepted: %+v", result)
					}
				} else if !result.Passed || result.ProviderWitnessCase != witnessCase || result.CasesVerified != 8 {
					t.Fatalf("provider witness was not reported: %+v", result)
				}
			}
		})
	}
}

func archiveLifecycleProviderWitness(t *testing.T, f instanceLifecycleFixture, start int, server *httptest.Server, policyPath, digest string,
	key ed25519.PrivateKey,
) {
	t.Helper()
	record := &f.records[start+4]
	progress := lifecycleProgressInput{Version: 1, PolicySHA256: digest, Steps: fixtureLifecycleProgress(f, start, 4)}
	path := writeReleaseFixture(t, f.root, record.Name+"-progress.json", marshalReleasePreflightFixture(t, progress))
	trace := fixtureLifecycleWitnessTrace(f, start+4, digest)
	args := []string{"build-receipt-witness", "lab", "compute", "--policy", policyPath, "--case", record.Name, "--lifecycle-progress", path}
	var output bytes.Buffer
	if err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken,
		bytes.NewReader(marshalReleasePreflightFixture(t, trace)), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	writeReleaseFixture(t, f.root, record.RawResult.Path, output.Bytes())
	record.RawResult.SHA256 = releaseSHA256(output.Bytes())
	signature := ed25519.Sign(key, output.Bytes())
	record.ReceiptLossWitnessSignature = &releaseArtifact{Path: record.Name + "-observer.sig", SHA256: releaseSHA256(signature)}
	writeReleaseFixture(t, f.root, record.ReceiptLossWitnessSignature.Path, signature)
}
