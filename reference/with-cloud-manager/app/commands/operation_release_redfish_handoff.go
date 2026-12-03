package commands

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/internal/operations"
)

type releaseRedfishHandoffResult struct {
	releaseRedfishHandoffPolicy
	Transfer     *operations.BareMetalReclaimTransfer `json:"transfer,omitempty"`
	Recovery     *operations.BareMetalHandoffRecovery `json:"recovery,omitempty"`
	Measurements *reclaimReleaseMeasurements          `json:"measurements,omitempty"`
	Issue        string                               `json:"issue,omitempty"`
	Passed       bool                                 `json:"passed"`
}

type redfishHandoffCheck struct {
	base      *url.URL
	policy    operationReleasePolicy
	archive   releaseArchive
	token     string
	transport http.RoundTripper
}

func (v redfishHandoffCheck) verify(ctx context.Context, files []releaseRedfishHandoffArchive,
	verified map[string]releaseVerifiedOperation, report *operationReleaseReport,
) {
	if len(v.policy.RedfishHandoffs) == 0 {
		return
	}
	cases := make(map[string]operationReleaseResult, len(report.Cases))
	for _, c := range report.Cases {
		cases[c.Case.Name] = c
	}
	archives := make(map[string]releaseRedfishHandoffArchive, len(files))
	for _, file := range files {
		archives[file.Name] = file
	}
	for _, plan := range v.policy.RedfishHandoffs {
		result := v.verifyOne(ctx, plan, archives[plan.Name], cases, verified)
		report.RedfishHandoffs = append(report.RedfishHandoffs, result)
		report.Passed = report.Passed && result.Passed
	}
}

func (v redfishHandoffCheck) verifyOne(ctx context.Context, plan releaseRedfishHandoffPolicy, file releaseRedfishHandoffArchive,
	cases map[string]operationReleaseResult, verified map[string]releaseVerifiedOperation,
) releaseRedfishHandoffResult {
	result := releaseRedfishHandoffResult{releaseRedfishHandoffPolicy: plan}
	deploy, shutdown := cases[plan.DeploymentCase], cases[plan.ShutdownCase]
	boot, off := verified[plan.DeploymentCase], verified[plan.ShutdownCase]
	if !deploy.Passed || deploy.RedfishDeployment == nil || !deploy.RedfishDeployment.Passed ||
		!shutdown.Passed || shutdown.RedfishPower == nil || !shutdown.RedfishPower.Passed ||
		shutdown.RedfishPower.afterBootOverride != "disabled" {
		result.Issue = "redfish_handoff_operation_unverified"
		return result
	}
	stage := verified[deploy.RedfishDeployment.StageCase]
	if !redfishHandoffOperationsMatch(plan.ReclaimID, stage.operation.BareMetalPXEAdmission,
		boot.operation.BareMetalPowerAdmission, off.operation.BareMetalPowerAdmission) {
		result.Issue = "redfish_handoff_generation_unverified"
		return result
	}
	if stage.terminalEvent.Sequence >= boot.approvalEvent.Sequence ||
		!redfishHandoffShutdownOrdered(deploy.RedfishDeployment, shutdown.RedfishPower, boot.terminalEvent, off.approvalEvent) {
		result.Issue = "redfish_handoff_order_unverified"
		return result
	}
	proof, issue := v.readReclaimProof(ctx, plan, file, boot.operation)
	if issue != "" {
		result.Issue = issue
		return result
	}
	if proof.requestedAt.Before(*shutdown.RedfishPower.AfterCheckedAt) {
		result.Issue = "redfish_handoff_order_unverified"
		return result
	}
	result.Transfer, result.Measurements, result.Passed = proof.transfer, &proof.measurements, true
	result.Recovery = boot.operation.BareMetalPowerAdmission.Handoff.Recovery
	return result
}

func redfishHandoffOperationsMatch(id string, stage, boot, shutdown *operations.BareMetalChangeAdmission) bool {
	if boot == nil || boot.Handoff == nil {
		return false
	}
	recovery := boot.Handoff.Recovery
	if recovery != nil && (!releaseIdentifier(recovery.ID) ||
		recovery.CredentialRevision < boot.CredentialRevision || recovery.OwnershipRevision < boot.OwnershipRevision ||
		(recovery.CredentialRevision == boot.CredentialRevision && recovery.OwnershipRevision != boot.OwnershipRevision)) {
		return false
	}
	for _, a := range [...]*operations.BareMetalChangeAdmission{stage, boot, shutdown} {
		if a == nil || a.Handoff == nil || a.Handoff.ReclaimID != id || a.CurrentRemoteIdentity != "" ||
			a.CredentialRevision != boot.CredentialRevision || a.OwnershipRevision != boot.OwnershipRevision ||
			a.Handoff.RemoteIdentity != boot.Handoff.RemoteIdentity || !a.Handoff.RequestedAt.Equal(boot.Handoff.RequestedAt) ||
			!sameRedfishHandoffRecovery(recovery, a.Handoff.Recovery) {
			return false
		}
	}
	return true
}

func sameRedfishHandoffRecovery(a, b *operations.BareMetalHandoffRecovery) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func redfishHandoffShutdownOrdered(deploy *releaseRedfishDeploymentResult, off *releaseRedfishChangeResult,
	bootTerminal, offApproval operations.OperationEvent,
) bool {
	return deploy.RecordedAt != nil && deploy.Boot.AfterCheckedAt != nil && off.AfterCheckedAt != nil &&
		!deploy.RecordedAt.After(off.beforeStartedAt) && !deploy.Boot.AfterCheckedAt.After(off.beforeStartedAt) &&
		bootTerminal.Sequence < offApproval.Sequence
}

type redfishHandoffReclaimProof struct {
	transfer     *operations.BareMetalReclaimTransfer
	requestedAt  time.Time
	measurements reclaimReleaseMeasurements
}

func (v redfishHandoffCheck) readReclaimProof(ctx context.Context, plan releaseRedfishHandoffPolicy, files releaseRedfishHandoffArchive,
	boot operations.Operation,
) (redfishHandoffReclaimProof, string) {
	var proof redfishHandoffReclaimProof
	raw, found := v.archive.readVerifiedWithin(files.Policy, maxReleasePolicy)
	if !found || files.Policy.SHA256 != plan.ReclaimPolicySHA256 {
		return proof, "redfish_handoff_reclaim_policy_unverified"
	}
	p, key, err := readReclaimReleasePolicy(raw, v.base, v.policy.Tenant, v.policy.Project)
	a := boot.BareMetalPowerAdmission
	ownership := a.OwnershipRevision
	recovery := a.Handoff.Recovery
	if recovery != nil {
		ownership = recovery.OwnershipRevision
		if p.Recovery != recovery.ID {
			return proof, "redfish_handoff_reclaim_policy_unverified"
		}
	}
	if err != nil || p.APIRevision != v.policy.Revision || p.Account != boot.Account || p.Site != boot.Region ||
		p.SystemID != boot.AssetID || p.Reclaim != plan.ReclaimID || p.TargetProject != plan.TargetProject ||
		p.OwnershipRevision != ownership || p.From.Before(v.policy.From) || p.Until.After(v.policy.Until) {
		return proof, "redfish_handoff_reclaim_policy_unverified"
	}
	payload, payloadOK := v.archive.readVerifiedWithin(files.Evidence, maxReleaseEvidence)
	signature, signatureOK := v.archive.readVerifiedWithin(files.Signature, ed25519.SignatureSize)
	signed, err := readSignedReclaimFiles(payload, signature, key, plan.ReclaimPolicySHA256)
	if !payloadOK || !signatureOK || err != nil {
		return proof, "redfish_handoff_reclaim_signature_unverified"
	}
	receipt, err := readReclaimReleaseReceipt(ctx, v.base, p, v.token, v.transport)
	if err != nil || !receipt.RequestedAt.Equal(a.Handoff.RequestedAt) {
		return proof, "redfish_handoff_reclaim_receipt_unverified"
	}
	if recovery != nil && (receipt.Recovery == nil || receipt.Recovery.ID != recovery.ID ||
		receipt.Recovery.CredentialRevision != recovery.CredentialRevision) {
		return proof, "redfish_handoff_reclaim_receipt_unverified"
	}
	deadline, ok := reclaimMaterialDeadline(p, receipt, signed)
	if !ok {
		return proof, "redfish_handoff_reclaim_receipt_unverified"
	}
	measurements, err := verifyReclaimReleaseMaterials(v.archive, p, signed, *receipt.ClaimedAt, deadline)
	if err != nil {
		return proof, "redfish_handoff_reclaim_materials_unverified"
	}
	return redfishHandoffReclaimProof{transfer: receipt.Transfer, requestedAt: receipt.RequestedAt, measurements: measurements}, ""
}
