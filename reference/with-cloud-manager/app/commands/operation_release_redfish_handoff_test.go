package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func TestOperationReleaseVerifiesRedfishHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		change      func(*redfishHandoffFixture)
	}{
		{name: "accepted"},
		{name: "approved-recovery", change: func(f *redfishHandoffFixture) {
			f.reclaim.recoverReceipt()
			f.reclaim.receipt.Recovery.RequestedAt = f.policy.From.Add(10*time.Minute + 30*time.Second)
		}},
		{name: "rebound-credential", change: fixtureReboundRedfishHandoff},
		{name: "recovery-inconsistent-across-operations", issue: "redfish_handoff_generation_unverified", change: func(f *redfishHandoffFixture) {
			fixtureReboundRedfishHandoff(f)
			f.admission[2].Handoff.Recovery = nil
		}},
		{name: "unexpected-approved-recovery", issue: "redfish_handoff_reclaim_policy_unverified", change: func(f *redfishHandoffFixture) {
			fixtureReboundRedfishHandoff(f)
			f.reclaim.policy.Recovery = "another-recovery"
		}},
		{name: "receipt-credential-mismatch", issue: "redfish_handoff_reclaim_receipt_unverified", change: func(f *redfishHandoffFixture) {
			fixtureReboundRedfishHandoff(f)
			f.reclaim.receipt.Recovery.CredentialRevision++
		}},
		{name: "wrong-case-reclaim", issue: "redfish_handoff_operation_unverified", change: func(f *redfishHandoffFixture) {
			f.admission[1].Handoff.ReclaimID = "another-reclaim"
		}},
		{name: "different-credential", issue: "redfish_handoff_generation_unverified", change: func(f *redfishHandoffFixture) {
			f.admission[2].CredentialRevision++
			f.shutdownBefore.CredentialRevision++
			f.shutdownAfter.CredentialRevision++
		}},
		{name: "unexpected-override", issue: "redfish_handoff_operation_unverified", change: func(f *redfishHandoffFixture) {
			f.shutdownAfter.Observation.BootOverride = "once-pxe"
		}},
		{name: "shutdown-before-installation", issue: "redfish_handoff_order_unverified", change: func(f *redfishHandoffFixture) {
			f.deployment.RecordedAt = new(f.shutdownBefore.CheckedAt.Add(time.Second))
		}},
		{name: "reclaim-before-off-readback", issue: "redfish_handoff_order_unverified", change: func(f *redfishHandoffFixture) {
			f.reclaim.receipt.RequestedAt = f.shutdownAfter.StartedAt.Add(-time.Second)
			for _, a := range f.admission {
				a.Handoff.RequestedAt = f.reclaim.receipt.RequestedAt
			}
		}},
		{name: "target-substitution", issue: "redfish_handoff_reclaim_policy_unverified", change: func(f *redfishHandoffFixture) {
			f.reclaim.policy.TargetProject = "wrong-successor"
		}},
		{name: "wrong-device", issue: "redfish_handoff_reclaim_policy_unverified", change: func(f *redfishHandoffFixture) {
			f.reclaim.policy.SystemID = "81fc2699-2cd1-433a-859c-f15353687d32"
		}},
		{name: "missing-transfer", issue: "redfish_handoff_reclaim_receipt_unverified", change: func(f *redfishHandoffFixture) {
			f.reclaim.receipt.Transfer = nil
		}},
		{name: "inner-signature-replaced", issue: "redfish_handoff_reclaim_signature_unverified"},
		{name: "material-replaced", issue: "redfish_handoff_reclaim_materials_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRedfishHandoffFixture(t)
			if tc.change != nil {
				tc.change(&f)
			}
			server := f.server(t, tc.name == "inner-signature-replaced")
			if tc.name == "material-replaced" {
				writeReclaimFixtureFile(t, f.root, "disk-a.log", []byte("replaced disk evidence"))
			}
			report, err := f.run(t, server, func(raw []byte) []byte {
				return attachHandoffFixture(t, raw, f.files)
			}, nil)
			if len(report.RedfishHandoffs) != 1 {
				t.Fatalf("missing handoff result: %+v %v", report, err)
			}
			handoff := report.RedfishHandoffs[0]
			if tc.issue != "" {
				if err == nil || report.Passed || handoff.Passed || handoff.Issue != tc.issue {
					t.Fatalf("expected %s: %+v %v", tc.issue, handoff, err)
				}
				if tc.issue != "redfish_handoff_operation_unverified" {
					for _, c := range report.Cases {
						if !c.Passed {
							t.Fatalf("individual operation was not accepted: %+v", c)
						}
					}
				}
				return
			}
			if err != nil || !report.Passed || !handoff.Passed || handoff.Transfer == nil || handoff.Transfer.TargetProject != "successor" ||
				handoff.Transfer.OwnershipRevision != f.reclaim.receipt.Transfer.OwnershipRevision ||
				!sameRedfishHandoffRecovery(handoff.Recovery, f.admission[0].Handoff.Recovery) || handoff.Measurements == nil ||
				handoff.Measurements.VerifiedDisks != 2 || handoff.Measurements.IsolatedNetworks != 2 {
				t.Fatalf("handoff evidence did not pass: %+v %v", report, err)
			}
		})
	}
}

func fixtureReboundRedfishHandoff(f *redfishHandoffFixture) {
	f.reclaim.recoverReceipt()
	receipt := &f.reclaim.receipt
	receipt.Recovery.RequestedAt = f.policy.From.Add(10*time.Minute + 30*time.Second)
	receipt.Recovery.CredentialRevision = 5
	receipt.OwnershipRevision = 4
	f.reclaim.policy.OwnershipRevision = 4
	receipt.Transfer.OwnershipRevision = 5
	for i := range f.admission {
		f.admission[i].Handoff.Recovery = &operations.BareMetalHandoffRecovery{
			ID: receipt.Recovery.ID, CredentialRevision: 5, OwnershipRevision: 4,
		}
	}
}

func TestOperationReleaseRedfishHandoffRequiresApprovedHistory(t *testing.T) {
	f := newRedfishHandoffFixture(t)
	f.policy.RedfishHandoffs = nil
	server := f.server(t, false)
	report, err := f.run(t, server, nil, nil)
	if err == nil || report.Passed || len(report.Cases) != 3 || !slices.Contains(report.Cases[0].Issues, "redfish_deployment_admission_unverified") {
		t.Fatalf("standalone release accepted historical admission: %+v %v", report, err)
	}
}

func TestOperationReleaseRedfishHandoffRejectsPolicyAndArchiveMismatch(t *testing.T) {
	t.Run("other-device-shutdown", func(t *testing.T) {
		f := newRedfishHandoffFixture(t)
		target := *f.policy.Cases[2].Target
		target.AssetID = "81fc2699-2cd1-433a-859c-f15353687d32"
		f.policy.Cases[2].Target = &target
		server := f.server(t, false)
		report, err := f.run(t, server, nil, nil)
		if err == nil || report.Passed || !strings.Contains(err.Error(), "invalid redfish handoff policy") {
			t.Fatalf("accepted different shutdown target: %+v %v", report, err)
		}
	})
	t.Run("unapproved-policy-digest", func(t *testing.T) {
		f := newRedfishHandoffFixture(t)
		server := f.server(t, false)
		file := f.files
		file.Policy.SHA256 = strings.Repeat("e", 64)
		report, err := f.run(t, server, func(raw []byte) []byte {
			return attachHandoffFixture(t, raw, file)
		}, nil)
		if err == nil || report.Passed || !strings.Contains(err.Error(), "invalid redfish handoff archive") {
			t.Fatalf("accepted a substituted reclaim policy: %+v %v", report, err)
		}
	})
}

func TestPrepareReleaseEvidenceIncludesVerifiedRedfishHandoff(t *testing.T) {
	f := newRedfishHandoffFixture(t)
	server := f.server(t, false)
	key, policyPath, digest := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f.releaseGateFixture}, server)
	selection := releaseLifecycleSelection(f.records)
	selection.RedfishHandoffs = []releaseRedfishHandoffArchive{f.files}
	selection.RedfishHandoffs[0].Evidence.SHA256 = ""
	selection.RedfishHandoffs[0].Signature.SHA256 = ""
	var output bytes.Buffer
	if err := runReleaseSelection(t, server, f.root, policyPath, selection, &output); err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)
	_, bundle, err := readSignedOperationEvidence(output.Bytes(), ed25519.Sign(key, output.Bytes()), pub, digest, f.policy)
	if err != nil || len(bundle.RedfishHandoffs) != 1 || bundle.RedfishHandoffs[0] != f.files {
		t.Fatalf("prepared bytes did not preserve the verified handoff: %+v %v", bundle.RedfishHandoffs, err)
	}
}

func attachHandoffFixture(t *testing.T, raw []byte, file releaseRedfishHandoffArchive) []byte {
	t.Helper()
	var bundle signedOperationEvidence
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	bundle.RedfishHandoffs = []releaseRedfishHandoffArchive{file}
	return marshalReclaimFixture(t, bundle)
}
