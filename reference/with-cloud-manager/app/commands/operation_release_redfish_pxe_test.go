package commands

import (
	"slices"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesRedfishPXE(t *testing.T) {
	for _, tc := range []struct {
		name, action, outcome, issue string
		editReport                   func(*cloud.RedfishHardwareEvidence)
		editEvents                   func([]operations.OperationEvent)
	}{
		{name: "stage", action: provider.StageBareMetalPXE, outcome: "accepted"},
		{name: "cancel with missing response", action: provider.CancelBareMetalPXE, outcome: "receipt-lost"},
		{name: "missing boot state", issue: "redfish_pxe_state_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.BootOverride = ""
		}},
		{name: "persistent override", issue: "redfish_pxe_state_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.BootOverride = "other"
		}},
		{name: "server powered on", issue: "redfish_pxe_state_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.PowerState = "on"
		}},
		{name: "no write needed", issue: "redfish_pxe_lifecycle_unverified", editEvents: func(e []operations.OperationEvent) {
			e[3].PowerEvidence.OutcomeReason = "boot_override_already_in_state"
		}},
		{name: "conditional write prevented", issue: "redfish_pxe_lifecycle_unverified", editEvents: func(e []operations.OperationEvent) {
			e[3].PowerEvidence.OutcomeReason = "boot_override_not_applied"
		}},
		{name: "incorrect terminal evidence", issue: "redfish_pxe_lifecycle_unverified", editEvents: func(e []operations.OperationEvent) {
			e[4].PowerEvidence.OutcomeReason = "desired_state_observed"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action, outcome := tc.action, tc.outcome
			if action == "" {
				action, outcome = provider.StageBareMetalPXE, "accepted"
			}
			f, before, after := redfishChangeReleaseFixture(t, action, outcome)
			if tc.editReport != nil {
				tc.editReport(&after)
			}
			writeRedfishChangeReports(t, &f, before, after)
			server := serveRedfishChangeReleaseFixture(t, f, tc.editEvents, nil)
			report, err := f.run(t, server, nil, nil)
			if tc.issue != "" {
				if err == nil || report.Passed || len(report.Cases) != 2 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
					t.Fatalf("expected %s: %+v %v", tc.issue, report, err)
				}
				return
			}
			if err != nil || !report.Passed || len(report.Cases) != 2 || report.Cases[0].RedfishPXE == nil ||
				!report.Cases[0].RedfishPXE.Passed || report.Cases[0].RedfishPXE.DispatchOutcome != outcome || report.Cases[0].RedfishPower != nil {
				t.Fatalf("PXE proof did not pass: %+v %v", report, err)
			}
		})
	}
}

func TestOperationReleaseRequiresRedfishPXEReports(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{name: "missing selector", edit: func(f *releaseGateFixture) { f.policy.Cases[0].RedfishPXE = nil }},
		{name: "power archive substituted", edit: func(f *releaseGateFixture) {
			f.records[0].RedfishPower, f.records[0].RedfishPXE = f.records[0].RedfishPXE, nil
		}},
		{name: "reused report", edit: func(f *releaseGateFixture) { f.records[0].RawResult = f.records[0].RedfishPXE.After }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, before, after := redfishChangeReleaseFixture(t, provider.StageBareMetalPXE, "accepted")
			writeRedfishChangeReports(t, &f, before, after)
			server := serveRedfishChangeReleaseFixture(t, f, nil, nil)
			tc.edit(&f)
			report, err := f.run(t, server, nil, nil)
			if err == nil || report.Passed {
				t.Fatalf("accepted incomplete PXE evidence: %+v %v", report, err)
			}
		})
	}
}
