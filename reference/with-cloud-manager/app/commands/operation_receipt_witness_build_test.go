package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestBuildReceiptLossWitness(t *testing.T) {
	for _, fault := range []string{"tencent", "alibaba", "huawei", "pre-observation-read", "second-write", "outside-window",
		"incomplete-read", "missing-receipt-digest", "wrong-target", "wrong-policy", "duplicate-key", "oversized",
		"wrong-api-build", "ledger-mismatch", "no-approved-witness"} {
		t.Run(fault, func(t *testing.T) {
			f := newReceiptLossReleaseFixture(t)
			witnessPublic, witnessPrivate := fixtureReceiptLossWitnessKey(t)
			reviewerPublic, reviewerPrivate := fixtureReceiptLossWitnessKey(t)
			c := &f.policy.Cases[0]
			c.ReceiptLossWitnessKey = hex.EncodeToString(witnessPublic)
			c.ProviderAPIVersion, f.policy.Cases[1].ProviderAPIVersion = f.records[0].ProviderAPIVersion, f.records[1].ProviderAPIVersion
			switch fault {
			case "alibaba":
				for i := range f.policy.Cases {
					f.policy.Cases[i].Provider, f.policy.Cases[i].Action = provider.AlibabaECS, "stop"
				}
			case "huawei":
				for i := range f.policy.Cases {
					f.policy.Cases[i].Provider = provider.HuaweiECS
				}
			case "wrong-api-build":
				f.headers = nil
			case "no-approved-witness":
				c.ReceiptLossWitnessKey = ""
			}
			wire := receiptLossLedgerFixture(f, "")
			if fault == "ledger-mismatch" {
				wire = receiptLossLedgerFixture(f, "missing-receipt-flag")
			}
			server := serveReleaseFixture(t, f, wire)
			f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", hex.EncodeToString(reviewerPublic)
			policy := marshalReleasePreflightFixture(t, f.policy)
			policyPath := writeReleaseFixture(t, f.root, "policy.json", policy)
			digest := releaseSHA256(policy)
			trace := newReceiptLossTraceFixture(f, digest)
			switch fault {
			case "pre-observation-read":
				trace.Events[5].At = f.policy.From.Add(118800 * time.Millisecond)
				trace.Events[6].At = f.policy.From.Add(118900 * time.Millisecond)
			case "second-write":
				request, accepted := trace.Events[0], trace.Events[1]
				request.At, accepted.At = f.policy.From.Add(121*time.Second), f.policy.From.Add(122*time.Second)
				trace.Events = append(trace.Events, request, accepted)
			case "outside-window":
				trace.ObservedUntil = f.policy.From.Add(119 * time.Second)
			case "incomplete-read":
				trace.Events = trace.Events[:len(trace.Events)-1]
			case "missing-receipt-digest":
				trace.Events[1].SHA256 = ""
			case "wrong-target":
				trace.AssetID = "another-instance"
			case "wrong-policy":
				trace.PolicySHA256 = releaseSHA256([]byte("another-policy"))
			}
			raw := marshalReleasePreflightFixture(t, trace)
			switch fault {
			case "duplicate-key":
				raw = append(raw[:len(raw)-1], []byte(`,"version":1}`)...)
			case "oversized":
				raw = append(raw, bytes.Repeat([]byte(" "), maxReleaseReceiptLossTrace)...)
			}
			args := []string{"build-receipt-witness", "lab", "compute", "--policy", policyPath, "--case", c.Name}
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), args, f.policy.APIBase, releaseFixtureToken, bytes.NewReader(raw), &output, server.Client().Transport)
			if fault != "tencent" && fault != "alibaba" && fault != "huawei" {
				if err == nil || output.Len() != 0 || strings.Contains(err.Error(), releaseFixtureToken) {
					t.Fatalf("bad trace yielded output: %d bytes, error %v", output.Len(), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			verifyBuiltReceiptLossWitness(t, f, server.Client().Transport, policyPath, digest, output.Bytes(), witnessPrivate, reviewerPrivate)
		})
	}
}

func newReceiptLossTraceFixture(f releaseGateFixture, digest string) releaseReceiptLossTrace {
	c, start := f.policy.Cases[0], f.policy.From
	state := "running"
	if c.Action == "stop" {
		state = "stopped"
	}
	return releaseReceiptLossTrace{Version: 1, PolicySHA256: digest, Case: c.Name, Operation: f.records[0].Operation,
		Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action, AssetID: c.Target.AssetID,
		ProviderAPIVersion: c.ProviderAPIVersion, ObservedFrom: start.Add(20 * time.Second), ObservedUntil: start.Add(3 * time.Minute),
		Events: []releaseReceiptLossTraceEvent{
			{Kind: "write_requested", At: start.Add(61 * time.Second), SHA256: releaseSHA256([]byte("observed write"))},
			{Kind: "write_accepted", At: start.Add(62 * time.Second), SHA256: releaseSHA256([]byte("observed provider receipt"))},
			{Kind: "reply_discarded", At: start.Add(63 * time.Second)},
			{Kind: "read_requested", At: start.Add(119 * time.Second)},
			{Kind: "read_observed", At: start.Add(119100 * time.Millisecond), PowerState: "transitioning"},
			{Kind: "read_requested", At: start.Add(119200 * time.Millisecond)},
			{Kind: "read_observed", At: start.Add(119500 * time.Millisecond), PowerState: state},
		}}
}

func verifyBuiltReceiptLossWitness(t *testing.T, f releaseGateFixture, transport http.RoundTripper, policyPath, digest string,
	raw []byte, witnessPrivate, reviewerPrivate ed25519.PrivateKey) {
	t.Helper()
	witnessSignature := ed25519.Sign(witnessPrivate, raw)
	entry := &f.records[0]
	writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
	entry.RawResult.SHA256 = releaseSHA256(raw)
	entry.ReceiptLossWitnessSignature = &releaseArtifact{Path: "witness.sig", SHA256: releaseSHA256(witnessSignature)}
	writeReleaseFixture(t, f.root, entry.ReceiptLossWitnessSignature.Path, witnessSignature)
	bundle := marshalReleasePreflightFixture(t, signedOperationEvidence{Version: 1, PolicySHA256: digest, Cases: f.records})
	signature := writeReleaseFixture(t, f.root, "reviewer.sig", ed25519.Sign(reviewerPrivate, bundle))
	args := []string{"verify-release", "lab", "compute", "--policy", policyPath, "--signature", signature, "--artifacts", f.root}
	var output bytes.Buffer
	if err := RunOperationsClient(t.Context(), args, f.policy.APIBase, releaseFixtureToken, bytes.NewReader(bundle), &output, transport); err != nil {
		t.Fatalf("release gate rejected generated witness: %v: %s", err, output.String())
	}
	var report operationReleaseReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || !report.Passed || len(report.Cases) != 2 ||
		report.Cases[0].ReceiptLossWitness == nil || !report.Cases[0].ReceiptLossWitness.Passed {
		t.Fatalf("receipt loss witness was not verified: %+v, %v", report.Cases, err)
	}
}
