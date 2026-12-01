package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesIndependentReceiptLossWitness(t *testing.T) {
	for _, tc := range []struct {
		name, provider, action, issue string
		invalidBundle                 bool
	}{
		{name: "tencent-start", provider: provider.TencentCVM, action: "start"},
		{name: "alibaba-stop", provider: provider.AlibabaECS, action: "stop"},
		{name: "huawei-start", provider: provider.HuaweiECS, action: "start"},
		{name: "missing-signature", invalidBundle: true},
		{name: "unsolicited-signature", invalidBundle: true},
		{name: "signature-reuses-raw-result", invalidBundle: true},
		{name: "incorrect-signer", issue: "receipt_loss_witness_signature_unverified"},
		{name: "tampered-observation", issue: "receipt_loss_witness_signature_unverified"},
		{name: "signature-digest-mismatch", issue: "receipt_loss_witness_archive_unverified"},
		{name: "oversized-observation", issue: "receipt_loss_witness_archive_unverified"},
		{name: "duplicate-json-key", issue: "receipt_loss_witness_mismatch"},
		{name: "wrong-policy-digest", issue: "receipt_loss_witness_mismatch"},
		{name: "other-operation", issue: "receipt_loss_witness_mismatch"},
		{name: "other-vendor-version", issue: "receipt_loss_witness_mismatch"},
		{name: "other-instance", issue: "receipt_loss_witness_mismatch"},
		{name: "other-scope", issue: "receipt_loss_witness_mismatch"},
		{name: "write-before-dispatch", issue: "receipt_loss_witness_mismatch"},
		{name: "missing-acceptance", issue: "receipt_loss_witness_mismatch"},
		{name: "missing-receipt-digest", issue: "receipt_loss_witness_mismatch"},
		{name: "drop-after-observation-began", issue: "receipt_loss_witness_mismatch"},
		{name: "incomplete-capture", issue: "receipt_loss_witness_mismatch"},
		{name: "capture-before-approved-window", issue: "receipt_loss_witness_mismatch"},
		{name: "write-replayed", issue: "receipt_loss_witness_mismatch"},
		{name: "wrong-final-state", issue: "receipt_loss_witness_mismatch"},
		{name: "late-readback", issue: "receipt_loss_witness_mismatch"},
		{name: "receipt-reused", issue: "receipt_loss_witness_receipt_reused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReceiptLossReleaseFixture(t)
			witnessPublic, witnessKey := fixtureReceiptLossWitnessKey(t)
			first := &f.policy.Cases[0]
			first.ReceiptLossWitnessKey = hex.EncodeToString(witnessPublic)
			first.ProviderAPIVersion = f.records[0].ProviderAPIVersion
			f.policy.Cases[1].ProviderAPIVersion = f.records[1].ProviderAPIVersion
			if tc.provider != "" {
				for i := range f.policy.Cases {
					f.policy.Cases[i].Provider, f.policy.Cases[i].Action = tc.provider, tc.action
				}
			}
			switch tc.name {
			case "unsolicited-signature":
				first.ReceiptLossWitnessKey = ""
			case "receipt-reused":
				f.policy.Cases[1].ExpectNoDispatch, f.policy.Cases[1].ExpectedStatus = false, "succeeded"
				f.records[1].ProviderRequestID = "fixture-independent-receipt"
			}
			report, err := f.run(t, serveReleaseFixture(t, f, receiptLossLedgerFixture(f, "")), func(data []byte) []byte {
				var bundle signedOperationEvidence
				if err := json.Unmarshal(data, &bundle); err != nil {
					t.Fatal(err)
				}
				fixtureArchiveReceiptLossWitness(t, f, tc.name, witnessKey, &bundle)
				return marshalReleasePreflightFixture(t, bundle)
			}, nil)
			if tc.invalidBundle {
				if err == nil || report.Version != 0 {
					t.Fatalf("invalid witness association produced a report: %+v, %v", report.Cases, err)
				}
				return
			}
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || report.Passed != wantPass || len(report.Cases) != 2 {
				t.Fatalf("witness report=%+v err=%v", report.Cases, err)
			}
			got := report.Cases[0]
			if !report.Cases[1].Passed || got.Passed != wantPass || got.ReceiptLossWitness == nil ||
				got.ReceiptLossWitness.Passed != wantPass || got.ReceiptLossWitness.Issue != tc.issue {
				t.Fatalf("witness gate=%+v err=%v", got.ReceiptLossWitness, err)
			}
		})
	}
}

func TestReceiptLossWitnessPolicyRequiresIndependentKeyAndPinnedVersion(t *testing.T) {
	for _, fault := range []string{"", "same-as-reviewer", "no-version", "no-ledger-readback", "malformed-key"} {
		t.Run(fault, func(t *testing.T) {
			f := newReceiptLossReleaseFixture(t)
			base, err := url.Parse("https://lab.example")
			if err != nil {
				t.Fatal(err)
			}
			reviewer, _ := fixtureReceiptLossWitnessKey(t)
			witness, _ := fixtureReceiptLossWitnessKey(t)
			f.policy.APIBase, f.policy.ReviewerPublicKey = base.String(), strings.ToUpper(hex.EncodeToString(reviewer))
			c := &f.policy.Cases[0]
			c.ReceiptLossWitnessKey = hex.EncodeToString(witness)
			c.ProviderAPIVersion = f.records[0].ProviderAPIVersion
			f.policy.Cases[1].ProviderAPIVersion = f.records[1].ProviderAPIVersion
			switch fault {
			case "same-as-reviewer":
				c.ReceiptLossWitnessKey = hex.EncodeToString(reviewer)
			case "no-version":
				c.ProviderAPIVersion = ""
			case "no-ledger-readback":
				c.RequireReceiptLossReadback = false
			case "malformed-key":
				c.ReceiptLossWitnessKey = "abc"
			}
			_, _, err = readOperationReleasePolicy(marshalReleasePreflightFixture(t, f.policy), base, f.policy.Tenant, f.policy.Project)
			if (err == nil) != (fault == "") {
				t.Fatalf("invalid result for witness policy: %v", err)
			}
		})
	}
}

func fixtureReceiptLossWitnessKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func fixtureArchiveReceiptLossWitness(t *testing.T, f releaseGateFixture, fault string, key ed25519.PrivateKey, bundle *signedOperationEvidence) {
	t.Helper()
	entry, c := &bundle.Cases[0], f.policy.Cases[0]
	start := f.policy.From
	state := "running"
	if c.Action == "stop" {
		state = "stopped"
	}
	witness := releaseReceiptLossWitness{Version: 1, PolicySHA256: bundle.PolicySHA256, Case: c.Name, Operation: entry.Operation,
		Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action, AssetID: entry.AssetID,
		ProviderAPIVersion: c.ProviderAPIVersion, ObservedFrom: start.Add(20 * time.Second), ObservedUntil: start.Add(3 * time.Minute),
		Writes: []releaseReceiptLossWrite{{
			RequestSHA256: releaseSHA256([]byte("fixture-write")), ReceiptSHA256: releaseSHA256([]byte("fixture-independent-receipt")),
			RequestAt: start.Add(61 * time.Second), AcceptedAt: start.Add(62 * time.Second), ReplyDiscardedAt: start.Add(63 * time.Second),
		}},
		Readback: releaseReceiptLossRead{RequestAt: start.Add(119 * time.Second), ObservedAt: start.Add(119500 * time.Millisecond), State: state}}
	switch fault {
	case "wrong-policy-digest":
		witness.PolicySHA256 = releaseSHA256([]byte("other-policy"))
	case "other-operation":
		witness.Operation = "op-other"
	case "other-vendor-version":
		witness.ProviderAPIVersion = "2000-01-01"
	case "other-instance":
		witness.AssetID = "foreign"
	case "other-scope":
		witness.Account = "unapproved"
	case "write-before-dispatch":
		witness.Writes[0].RequestAt = start.Add(59 * time.Second)
	case "missing-acceptance":
		witness.Writes[0].AcceptedAt = time.Time{}
	case "missing-receipt-digest":
		witness.Writes[0].ReceiptSHA256 = ""
	case "drop-after-observation-began":
		witness.Writes[0].ReplyDiscardedAt = start.Add(119100 * time.Millisecond)
	case "incomplete-capture":
		witness.ObservedUntil = start.Add(119 * time.Second)
	case "capture-before-approved-window":
		witness.ObservedFrom = start.Add(-time.Second)
	case "write-replayed":
		witness.Writes = append(witness.Writes, witness.Writes[0])
	case "wrong-final-state":
		witness.Readback.State = "stopped"
	case "late-readback":
		witness.Readback.ObservedAt = start.Add(121 * time.Second)
	}
	raw := marshalReleasePreflightFixture(t, witness)
	switch fault {
	case "oversized-observation":
		raw = append(raw, bytes.Repeat([]byte(" "), maxReleaseReceiptLossWitness)...)
	case "duplicate-json-key":
		raw = append(raw[:len(raw)-1], []byte(`,"version":1}`)...)
	case "incorrect-signer":
		_, key = fixtureReceiptLossWitnessKey(t)
	}
	signature := ed25519.Sign(key, raw)
	if fault == "tampered-observation" {
		raw = append(raw, '\n')
	}
	writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
	entry.RawResult.SHA256 = releaseSHA256(raw)
	switch fault {
	case "missing-signature":
		return
	case "signature-reuses-raw-result":
		artifact := entry.RawResult
		entry.ReceiptLossWitnessSignature = &artifact
		return
	}
	artifact := releaseArtifact{Path: "independent-receipt-loss.sig", SHA256: releaseSHA256(signature)}
	writeReleaseFixture(t, f.root, artifact.Path, signature)
	if fault == "signature-digest-mismatch" {
		artifact.SHA256 = releaseSHA256([]byte("different file"))
	}
	entry.ReceiptLossWitnessSignature = &artifact
}
