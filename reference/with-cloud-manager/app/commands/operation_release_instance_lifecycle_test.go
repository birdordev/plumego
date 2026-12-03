package commands

import (
	"strings"
	"testing"
	"time"
)

func TestAcceptanceOperationReleaseBindsPriorityCloudInstanceLifecycles(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*instanceLifecycleFixture)
	}{
		{name: "all-three-clouds"},
		{name: "other-instance", issue: "instance_lifecycle_target_mismatch", edit: func(f *instanceLifecycleFixture) {
			f.records[1].AssetID, f.ledger[1].AssetID = "other-instance", "other-instance"
		}},
		{name: "different-detached-volume", issue: "instance_lifecycle_target_mismatch", edit: func(f *instanceLifecycleFixture) {
			f.ledger[2].VolumeID = "different-disk"
		}},
		{name: "accepted-before-previous-terminal", issue: "instance_lifecycle_order_unverified", edit: func(f *instanceLifecycleFixture) {
			f.ledger[1].CreatedAt = f.ledger[0].UpdatedAt.Add(-time.Second)
		}},
		{name: "reused-event-sequence", issue: "instance_lifecycle_order_unverified", edit: func(f *instanceLifecycleFixture) {
			f.pages[1].Events[0].Sequence = f.pages[0].NextAfter
			f.pages[1].Events[0].CursorFingerprint = f.pages[1].Events[0].CursorFingerprintFor(f.ledger[1].ID)
		}},
		{name: "invalid-terminal-fingerprint", issue: "instance_lifecycle_order_unverified", edit: func(f *instanceLifecycleFixture) {
			f.pages[0].Events[2].CursorFingerprint = strings.Repeat("e", 64)
		}},
		{name: "manual-success", issue: "instance_lifecycle_readback_unverified", edit: func(f *instanceLifecycleFixture) {
			f.ledger[6].OutcomeReason = "manual_resolution"
		}},
		{name: "cleanup-targets-test-data-disk", issue: "instance_lifecycle_readback_unverified", edit: func(f *instanceLifecycleFixture) {
			f.ledger[7].InstanceRetirementIntent.SystemDiskID = f.policy.InstanceLifecycles[0].DataVolumeID
		}},
		{name: "receipt-loss-not-proven", issue: "instance_lifecycle_case_unverified", edit: func(f *instanceLifecycleFixture) {
			f.pages[4].Events[1].PowerEvidence = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstanceLifecycleFixture(t)
			if tc.edit != nil {
				tc.edit(&f)
			}
			out, err := f.run(t, f.server(t), nil, nil)
			if len(out.InstanceLifecycles) != 3 || len(out.Cases) != 24 {
				t.Fatalf("missing ordered lifecycle reports: %+v %v", out.InstanceLifecycles, err)
			}
			if tc.issue != "" {
				if err == nil || out.Passed || out.InstanceLifecycles[0].Passed ||
					out.InstanceLifecycles[0].Issue != tc.issue || out.InstanceLifecycles[0].FailedCase == "" ||
					!out.InstanceLifecycles[1].Passed || !out.InstanceLifecycles[2].Passed {
					t.Fatalf("wanted %q in first lifecycle: %+v %v", tc.issue, out.InstanceLifecycles, err)
				}
				return
			}
			if err != nil || !out.Passed {
				t.Fatalf("complete priority cloud workflow was rejected: %+v %v", out.InstanceLifecycles, err)
			}
			for i, result := range out.InstanceLifecycles {
				if !result.Passed || result.CasesVerified != 8 || result.ReceiptLossCase != f.policy.InstanceLifecycles[i].Cases[4] ||
					result.InstanceID != f.ledger[i*8].AssetID || result.DataVolumeID != f.ledger[i*8+1].VolumeID {
					t.Fatalf("incomplete lifecycle evidence: %+v", result)
				}
			}
		})
	}
}

func TestOperationReleaseRejectsIncompleteInstanceLifecyclePolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*operationReleasePolicy)
	}{
		{name: "missing-third-cloud", edit: func(p *operationReleasePolicy) { p.InstanceLifecycles = p.InstanceLifecycles[:2] }},
		{name: "three-plans-for-two-clouds", edit: func(p *operationReleasePolicy) {
			for i := 16; i < len(p.Cases); i++ {
				p.Cases[i].Provider = p.Cases[8].Provider
			}
		}},
		{name: "case-out-of-order", edit: func(p *operationReleasePolicy) {
			cases := p.InstanceLifecycles[0].Cases
			cases[1], cases[2] = cases[2], cases[1]
		}},
		{name: "case-reused-for-second-stop", edit: func(p *operationReleasePolicy) {
			p.InstanceLifecycles[0].Cases[6] = p.InstanceLifecycles[0].Cases[3]
		}},
		{name: "missing-receipt-loss-case", edit: func(p *operationReleasePolicy) { p.Cases[4].RequireReceiptLossReadback = false }},
		{name: "witness-requirement-without-lifecycles", edit: func(p *operationReleasePolicy) {
			p.RequireInstanceLifecycleProviderWitness = true
			p.InstanceLifecycles = nil
		}},
		{name: "witness-missing-for-one-provider", edit: func(p *operationReleasePolicy) {
			p.RequireInstanceLifecycleProviderWitness = true
			p.Cases[4].ReceiptLossWitnessKey = strings.Repeat("b", 64)
			p.Cases[12].ReceiptLossWitnessKey = strings.Repeat("c", 64)
		}},
		{name: "dynamic-witness-without-resource-kind", edit: func(p *operationReleasePolicy) {
			p.Cases[4].ReceiptLossWitnessKey = strings.Repeat("b", 64)
			p.Cases[4].ExpectedResourceKind = ""
		}},
		{name: "version-unpinned", edit: func(p *operationReleasePolicy) { p.Cases[0].ProviderAPIVersion = "" }},
		{name: "unsupported-preserving-delete", edit: func(p *operationReleasePolicy) { p.Cases[7].Action = "delete" }},
		{name: "mixed-regions", edit: func(p *operationReleasePolicy) { p.Cases[1].Region = "ap-other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstanceLifecycleFixture(t)
			tc.edit(&f.policy)
			if out, err := f.run(t, f.server(t), nil, nil); err == nil || out.Passed || len(out.Cases) != 0 {
				t.Fatalf("incomplete lifecycle policy reached online verification: %+v %v", out.InstanceLifecycles, err)
			}
		})
	}
}
