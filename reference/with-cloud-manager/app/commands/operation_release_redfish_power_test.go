package commands

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

func TestOperationReleaseVerifiesRedfishPower(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		lost        bool
		editReport  func(*cloud.RedfishHardwareEvidence)
		editEvents  func([]operations.OperationEvent)
		editOp      func(*operations.Operation)
	}{
		{name: "accepted shutdown"},
		{name: "lost receipt power on", lost: true},
		{name: "firmware changed", issue: "redfish_power_version_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.BMCFirmware = []string{"7.1.13.0"}
		}},
		{name: "BIOS release date changed", issue: "redfish_power_version_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.BIOSVersion = "P79 v1.45 (12/07/2017)"
		}},
		{name: "different physical system", issue: "redfish_power_target_mismatch", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.SystemUUID = r.Observation.ServiceUUID
		}},
		{name: "credential revision changed", issue: "redfish_power_target_mismatch", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.CredentialRevision++
		}},
		{name: "same power state", issue: "redfish_power_state_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.Observation.PowerState = "on"
		}},
		{name: "post-state before terminal", issue: "redfish_power_window_unverified", editReport: func(r *cloud.RedfishHardwareEvidence) {
			r.StartedAt = r.StartedAt.Add(-2 * time.Second)
		}},
		{name: "missing readback evidence", issue: "redfish_power_lifecycle_unverified", editEvents: func(e []operations.OperationEvent) {
			e[3].PowerEvidence = nil
		}},
		{name: "power already in state", issue: "redfish_power_lifecycle_unverified", editEvents: func(e []operations.OperationEvent) {
			e[3].PowerEvidence.OutcomeReason = "power_already_in_state"
		}},
		{name: "prewrite failure instead of lost receipt", issue: "redfish_power_lifecycle_unverified", lost: true, editEvents: func(e []operations.OperationEvent) {
			e[3].PowerEvidence.OutcomeReason = "power_submission_not_sent"
		}},
		{name: "accepted instead of lost", issue: "redfish_power_lifecycle_unverified", lost: true, editEvents: func(e []operations.OperationEvent) {
			e[3].PowerEvidence.OutcomeReason = "provider_accepted"
		}},
		{name: "missing independent approval", issue: "redfish_power_readback_unverified", editOp: func(o *operations.Operation) {
			o.BareMetalPowerAdmission.IndependentlyApproved = false
		}},
		{name: "deployment boot", issue: "redfish_power_admission_unverified", editOp: func(o *operations.Operation) {
			o.BareMetalPowerAdmission.DeploymentBoot = true
		}},
		{name: "old worker", issue: "dispatch_worker_revision_unverified", editEvents: func(e []operations.OperationEvent) {
			e[2].DispatchWorkerRevision = strings.Repeat("b", 40)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, before, after := redfishPowerReleaseFixture(t, tc.lost)
			if tc.editReport != nil {
				tc.editReport(&after)
			}
			writeRedfishChangeReports(t, &f, before, after)
			server := serveRedfishChangeReleaseFixture(t, f, tc.editEvents, tc.editOp)
			report, err := f.run(t, server, nil, nil)
			if tc.issue == "" {
				if err != nil || !report.Passed || len(report.Cases) != 2 || report.Cases[0].RedfishPower == nil ||
					!report.Cases[0].RedfishPower.Passed ||
					report.Cases[0].RedfishPower.DispatchOutcome != f.policy.Cases[0].RedfishPower.DispatchOutcome {
					t.Fatalf("Redfish power proof did not pass: %+v %v", report, err)
				}
				return
			}
			if err == nil || report.Passed || len(report.Cases) != 2 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
				t.Fatalf("expected rejection %q: %+v %v", tc.issue, report, err)
			}
		})
	}
}

func TestOperationReleaseRequiresRedfishPowerReports(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{name: "missing selector", edit: func(f *releaseGateFixture) { f.policy.Cases[0].RedfishPower = nil }},
		{name: "missing reports", edit: func(f *releaseGateFixture) { f.records[0].RedfishPower = nil }},
		{name: "reused report", edit: func(f *releaseGateFixture) { f.records[0].RawResult = f.records[0].RedfishPower.After }},
		{name: "version cohort mismatch", edit: func(f *releaseGateFixture) {
			f.policy.Cases[1].RedfishPower.BIOSVersion = "3.2.2"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, before, after := redfishPowerReleaseFixture(t, false)
			writeRedfishChangeReports(t, &f, before, after)
			server := serveRedfishChangeReleaseFixture(t, f, nil, nil)
			tc.edit(&f)
			if report, err := f.run(t, server, nil, nil); err == nil || report.Passed {
				t.Fatalf("accepted incomplete evidence: %+v %v", report, err)
			}
		})
	}
}

func redfishPowerReleaseFixture(t *testing.T, lost bool) (releaseGateFixture, cloud.RedfishHardwareEvidence, cloud.RedfishHardwareEvidence) {
	t.Helper()
	if lost {
		return redfishChangeReleaseFixture(t, "power-on-bare-metal", "receipt-lost")
	}
	return redfishChangeReleaseFixture(t, "shutdown-bare-metal", "accepted")
}

func redfishChangeReleaseFixture(t *testing.T, action, outcome string) (releaseGateFixture, cloud.RedfishHardwareEvidence, cloud.RedfishHardwareEvidence) {
	t.Helper()
	const device = "10101010-2121-4343-8282-545454545454"
	const service = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	const version = "1.16.0"
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
	transition := redfishChangeTransition(action)
	for i := range f.policy.Cases {
		c := &f.policy.Cases[i]
		c.Provider, c.Action, c.Region, c.ProviderAPIVersion = provider.Redfish, action, "site-a", version
		c.Target = &releaseOperationTarget{ResourceKind: provider.BareMetal, AssetID: device}
		change := &releaseRedfishChangeCase{ServiceUUID: service, BIOSVersion: "P79 v1.45 (12/06/2017)", BMCFirmware: []string{"7.1.12.0"}}
		if transition.pxe {
			c.RedfishPXE = change
		} else {
			c.RedfishPower = change
		}
		if c.ExpectedStatus == "succeeded" {
			change.DispatchOutcome = outcome
		}
		f.records[i].AssetID, f.records[i].ProviderAPIVersion, f.records[i].ProviderRequestID = device, version, ""
	}
	c := f.policy.Cases[0]
	change := c.redfishChange()
	before := cloud.RedfishHardwareEvidence{
		Version: 1, Tenant: f.policy.Tenant, Project: f.policy.Project, Provider: c.Provider, Account: c.Account, Site: c.Region,
		CredentialRevision: 3, OwnershipRevision: 2, BuildRevision: f.policy.Revision,
		StartedAt: f.policy.From.Add(time.Second), CheckedAt: f.policy.From.Add(2 * time.Second),
		Observation: redfish.HardwareObservation{ServiceUUID: service, SystemUUID: device, RedfishVersion: version, BIOSVersion: change.BIOSVersion,
			BMCFirmware: slices.Clone(change.BMCFirmware), PowerState: transition.before},
	}
	after := before
	after.Observation.PowerState = transition.after
	if transition.pxe {
		before.Observation.PowerState, after.Observation.PowerState = "off", "off"
		before.Observation.BootOverride, after.Observation.BootOverride = transition.before, transition.after
	}
	after.StartedAt, after.CheckedAt = before.StartedAt.Add(2*time.Minute), before.CheckedAt.Add(2*time.Minute)
	return f, before, after
}

func writeRedfishChangeReports(t *testing.T, f *releaseGateFixture, before, after cloud.RedfishHardwareEvidence) {
	t.Helper()
	file := func(name string, report cloud.RedfishHardwareEvidence) releaseArtifact {
		t.Helper()
		data := marshalReleasePreflightFixture(t, report)
		writeReleaseFixture(t, f.root, name, data)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
	}
	proofs := &releaseRedfishChangeArchive{Before: file("redfish-before.json", before), After: file("redfish-after.json", after)}
	if f.policy.Cases[0].RedfishPXE != nil {
		f.records[0].RedfishPXE = proofs
	} else {
		f.records[0].RedfishPower = proofs
	}
}

func serveRedfishChangeReleaseFixture(t *testing.T, f releaseGateFixture, editEvents func([]operations.OperationEvent),
	editOp func(*operations.Operation)) *httptest.Server {
	t.Helper()
	c := f.policy.Cases[0]
	transition := redfishChangeTransition(c.Action)
	return serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
		if op, ok := data.(operations.Operation); ok {
			op.ResourceKind = provider.BareMetal
			admission := &operations.BareMetalChangeAdmission{CredentialRevision: 3, OwnershipRevision: 2,
				CurrentRemoteIdentity: "redfish:" + c.redfishChange().ServiceUUID + ":" + c.Region}
			if transition.pxe {
				op.BareMetalPXEAdmission = admission
			} else {
				op.BareMetalPowerAdmission = admission
			}
			if op.Status == "succeeded" {
				op.OutcomeReason, admission.IndependentlyApproved = transition.terminalReason, true
				if editOp != nil {
					editOp(&op)
				}
			}
			return http.StatusOK, op
		}
		if strings.HasSuffix(r.URL.Path, "/op-succeeded/events") {
			reason := "provider_accepted"
			if c.redfishChange().DispatchOutcome == "receipt-lost" {
				reason = "submission_outcome_unknown"
			}
			recorded := func(reason string) *operations.OperationEventPowerEvidence {
				return &operations.OperationEventPowerEvidence{OutcomeReason: reason, ProviderReceiptPresent: new(false)}
			}
			created := f.policy.From.Add(time.Minute)
			events := []operations.OperationEvent{
				{Sequence: 10, Status: "awaiting_approval", RecordedAt: created},
				{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
				{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision, PowerEvidence: recorded("dispatch_recorded")},
				{Sequence: 13, Status: "observing", RecordedAt: created.Add(3 * time.Second), PowerEvidence: recorded(reason)},
				{Sequence: 14, Status: "succeeded", RecordedAt: created.Add(time.Minute), PowerEvidence: recorded(transition.terminalReason)},
			}
			if editEvents != nil {
				editEvents(events)
			}
			for i := range events {
				events[i].CursorFingerprint = events[i].CursorFingerprintFor("op-succeeded")
			}
			return http.StatusOK, operations.EventPage{Events: events, NextAfter: events[len(events)-1].Sequence}
		}
		return http.StatusOK, data
	})
}
