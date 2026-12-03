package commands

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesRedfishDeployment(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*releaseGateFixture, *operations.BareMetalDeployment)
	}{
		{name: "ordered installation"},
		{name: "wrong image", issue: "redfish_deployment_binding_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.ImageSHA256 = strings.Repeat("e", 64)
		}},
		{name: "wrong installer", issue: "redfish_deployment_binding_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.Installer = "other-installer"
		}},
		{name: "wrong system", issue: "redfish_deployment_binding_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.SystemID = "10101010-2121-4343-8282-111111111111"
		}},
		{name: "wrong stage", issue: "redfish_deployment_binding_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.StageOperation = "op-other-pxe"
		}},
		{name: "failed installation", issue: "redfish_deployment_receipt_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.State = "failed"
		}},
		{name: "unmatched installer digest", issue: "redfish_deployment_receipt_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.EvidenceSHA256 = strings.Repeat("e", 64)
		}},
		{name: "expired installer receipt", issue: "redfish_deployment_window_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.ExpiresAt = *r.RecordedAt
		}},
		{name: "installation reported before boot", issue: "redfish_deployment_window_unverified", edit: func(_ *releaseGateFixture, r *operations.BareMetalDeployment) {
			r.RecordedAt = new(r.CreatedAt.Add(time.Second))
		}},
		{name: "unverified installation archive", issue: "redfish_deployment_installation_unverified", edit: func(f *releaseGateFixture, _ *operations.BareMetalDeployment) {
			f.records[0].RedfishDeployment.Installation.SHA256 = strings.Repeat("e", 64)
		}},
		{name: "unverified PXE evidence", issue: "redfish_deployment_stage_unverified", edit: func(f *releaseGateFixture, _ *operations.BareMetalDeployment) {
			f.records[1].RedfishPXE.After.SHA256 = strings.Repeat("e", 64)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, receipt := redfishDeploymentReleaseFixture(t)
			if tc.edit != nil {
				tc.edit(&f, &receipt)
			}
			server := serveRedfishDeploymentReleaseFixture(t, f, receipt)
			report, err := f.run(t, server, nil, nil)
			if tc.issue != "" {
				if err == nil || report.Passed || len(report.Cases) != 2 || !slices.Contains(report.Cases[0].Issues, tc.issue) {
					t.Fatalf("expected %s: %+v %v", tc.issue, report, err)
				}
				return
			}
			if err != nil || !report.Passed || len(report.Cases) != 2 || report.Cases[0].RedfishDeployment == nil ||
				!report.Cases[0].RedfishDeployment.Passed || report.Cases[1].RedfishPXE == nil || !report.Cases[1].RedfishPXE.Passed {
				t.Fatalf("deployment proof did not pass: %+v %v", report, err)
			}
		})
	}
}

func TestOperationReleaseRequiresRedfishDeploymentPair(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*releaseGateFixture)
	}{
		{name: "missing stage case", edit: func(f *releaseGateFixture) {
			f.policy.Cases[0].RedfishDeployment.StageCase = "missing"
		}},
		{name: "invalid stage action", edit: func(f *releaseGateFixture) {
			f.policy.Cases[1].Action = provider.CancelBareMetalPXE
		}},
		{name: "different stage firmware", edit: func(f *releaseGateFixture) {
			f.policy.Cases[1].RedfishPXE.BMCFirmware = []string{"7.1.99"}
		}},
		{name: "reused installation evidence", edit: func(f *releaseGateFixture) {
			f.records[0].RawResult = f.records[0].RedfishDeployment.Installation
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, receipt := redfishDeploymentReleaseFixture(t)
			server := serveRedfishDeploymentReleaseFixture(t, f, receipt)
			tc.edit(&f)
			if report, err := f.run(t, server, nil, nil); err == nil || report.Passed {
				t.Fatalf("accepted incomplete deployment evidence: %+v %v", report, err)
			}
		})
	}
}

func redfishDeploymentReleaseFixture(t *testing.T) (releaseGateFixture, operations.BareMetalDeployment) {
	t.Helper()
	f, before, after := redfishChangeReleaseFixture(t, provider.StageBareMetalPXE, "accepted")
	stage, boot := f.policy.Cases[0], f.policy.Cases[0]
	stage.Name = "stage"
	boot.Name, boot.Action = "boot", "power-on-bare-metal"
	boot.RedfishDeployment = &releaseRedfishDeploymentCase{releaseRedfishChangeCase: *stage.RedfishPXE,
		StageCase: stage.Name, DeploymentID: "physical-deployment", ImageSHA256: strings.Repeat("a", 64), Installer: "site-installer"}
	boot.RedfishPXE = nil
	f.policy.Cases[0], f.policy.Cases[1] = boot, stage
	f.records[0].Name, f.records[0].Operation = boot.Name, "op-boot"
	f.records[1].Name, f.records[1].Operation = stage.Name, "op-stage"
	file := func(name string, report cloud.RedfishHardwareEvidence) releaseArtifact {
		t.Helper()
		data := marshalReleasePreflightFixture(t, report)
		writeReleaseFixture(t, f.root, name, data)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
	}
	f.records[1].RedfishPXE = &releaseRedfishChangeArchive{Before: file("stage-before.json", before), After: file("stage-after.json", after)}
	bootBefore, bootAfter := after, after
	bootBefore.StartedAt, bootBefore.CheckedAt = after.StartedAt.Add(30*time.Second), after.CheckedAt.Add(30*time.Second)
	bootAfter.StartedAt, bootAfter.CheckedAt = after.StartedAt.Add(2*time.Minute), after.CheckedAt.Add(2*time.Minute)
	bootAfter.Observation.PowerState, bootAfter.Observation.BootOverride = "on", "disabled"
	installation := []byte("fixture installer evidence")
	writeReleaseFixture(t, f.root, "installation.json", installation)
	digest := releaseSHA256(installation)
	f.records[0].RedfishDeployment = &releaseRedfishDeploymentArchive{
		releaseRedfishChangeArchive: releaseRedfishChangeArchive{Before: file("boot-before.json", bootBefore), After: file("boot-after.json", bootAfter)},
		Installation:                releaseArtifact{Path: "installation.json", SHA256: digest},
	}
	created := f.policy.From.Add(3*time.Minute + time.Second)
	return f, operations.BareMetalDeployment{
		BareMetalDeploymentInput: operations.BareMetalDeploymentInput{StageOperation: "op-stage", BootOperation: "op-boot",
			ImageSHA256: boot.RedfishDeployment.ImageSHA256, Installer: boot.RedfishDeployment.Installer},
		ID: boot.RedfishDeployment.DeploymentID, Account: boot.Account, Site: boot.Region, SystemID: boot.Target.AssetID,
		State: "installed", EvidenceSHA256: digest, CreatedAt: created, ExpiresAt: created.Add(2 * time.Hour),
		RecordedAt: new(f.policy.From.Add(5 * time.Minute)),
	}
}

func serveRedfishDeploymentReleaseFixture(t *testing.T, f releaseGateFixture, receipt operations.BareMetalDeployment) *httptest.Server {
	t.Helper()
	f.additionalRead = func(r *http.Request) any {
		if strings.HasSuffix(r.URL.Path, "/bare-metal/deployments/"+receipt.ID) {
			return receipt
		}
		return nil
	}
	return serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
		boot := strings.Contains(r.URL.Path, "/op-boot")
		c := f.policy.Cases[1]
		if boot {
			c = f.policy.Cases[0]
		}
		created := f.policy.From.Add(time.Minute)
		if boot {
			created = f.policy.From.Add(3 * time.Minute)
		}
		finished := created.Add(time.Minute)
		reason := redfishChangeTransition(c.Action).terminalReason
		if op, ok := data.(operations.Operation); ok {
			op.ResourceKind, op.CreatedAt, op.UpdatedAt, op.OutcomeReason = provider.BareMetal, created, &finished, reason
			admission := &operations.BareMetalChangeAdmission{CredentialRevision: 3, OwnershipRevision: 2,
				CurrentRemoteIdentity: "redfish:" + c.redfishChange().ServiceUUID + ":" + c.Region,
				IndependentlyApproved: true, DeploymentBoot: boot}
			if boot {
				op.BareMetalPowerAdmission, op.BareMetalDeployment = admission, &operations.BareMetalDeploymentView{Deployment: &receipt}
			} else {
				op.BareMetalPXEAdmission = admission
			}
			return http.StatusOK, op
		}
		if strings.HasSuffix(r.URL.Path, "/events") {
			recorded := func(reason string) *operations.OperationEventPowerEvidence {
				return &operations.OperationEventPowerEvidence{OutcomeReason: reason, ProviderReceiptPresent: new(false)}
			}
			events := []operations.OperationEvent{
				{Sequence: 1, Status: "awaiting_approval", RecordedAt: created},
				{Sequence: 2, Status: "queued", RecordedAt: created.Add(2 * time.Second)},
				{Sequence: 3, Status: "applying", RecordedAt: created.Add(3 * time.Second), DispatchWorkerRevision: f.policy.Revision, PowerEvidence: recorded("dispatch_recorded")},
				{Sequence: 4, Status: "observing", RecordedAt: created.Add(4 * time.Second), PowerEvidence: recorded("provider_accepted")},
				{Sequence: 5, Status: "succeeded", RecordedAt: finished, PowerEvidence: recorded(reason)},
			}
			operation := "op-stage"
			if boot {
				operation = "op-boot"
			}
			for i := range events {
				events[i].CursorFingerprint = events[i].CursorFingerprintFor(operation)
			}
			return http.StatusOK, operations.EventPage{Events: events, NextAfter: 5}
		}
		return http.StatusOK, data
	})
}
