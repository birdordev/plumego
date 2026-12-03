package commands

import (
	"crypto/sha256"
	"slices"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/operations"
)

type releaseRecoveryReadbackPolicy struct {
	Source         string `json:"source"`
	WorkloadSHA256 string `json:"workload_sha256"`
}

func (p releaseRecoveryReadbackPolicy) valid() bool {
	return releaseIdentifier(p.Source) && validReleaseHex(p.WorkloadSHA256, sha256.Size)
}

type releaseRecoveryReadbackArchive struct {
	Workload       releaseArtifact `json:"workload"`
	ClientReport   releaseArtifact `json:"client_report"`
	Reconciliation releaseArtifact `json:"reconciliation"`
	ArchiveExport  releaseArtifact `json:"archive_export"`
}

func (f releaseRecoveryReadbackArchive) artifacts() []releaseArtifact {
	return []releaseArtifact{f.Workload, f.ClientReport, f.Reconciliation, f.ArchiveExport}
}

func verifyReleaseRecoveryReadback(archive releaseArchive, policy operationReleasePolicy, timeline releaseRecoveryTimeline,
	approved releaseRecoveryReadbackPolicy, files releaseRecoveryReadbackArchive, proof operations.RecoveryProof,
	effects map[string]verifiedRecoveryEffect,
) string {
	const invalid = "recovery_admission_reconciliation_unverified"
	if proof.Version != operations.RecoveryProofReconciliationVersion || !slices.Contains(proof.AdmissionReconciliationSHA256, files.Reconciliation.SHA256) {
		return "recovery_thaw_reconciliation_mismatch"
	}
	workload, workloadOK := archive.readVerified(files.Workload)
	client, clientOK := archive.readVerified(files.ClientReport)
	readback, readbackOK := archive.readVerified(files.Reconciliation)
	exported, exportOK := archive.readVerified(files.ArchiveExport)
	if !workloadOK || !clientOK || !readbackOK || !exportOK {
		return invalid
	}
	input := admissionReviewReadback{Workload: string(workload), ClientReport: string(client), Reconciliation: string(readback)}
	evidence, err := input.verify(proof.CutoffAt)
	if err != nil {
		return invalid
	}
	base, err := projecthttp.BaseURL(policy.APIBase)
	if err != nil || !matchesCapacityBase(evidence.client.APIBase, base) || evidence.result.ManifestSHA256 != approved.WorkloadSHA256 ||
		evidence.client.Tenant != timeline.Tenant || evidence.client.Project != timeline.Project ||
		evidence.client.From.Before(policy.From) || evidence.client.From.After(timeline.RecoveryPointAt) || evidence.client.Until.After(policy.Until) ||
		evidence.result.StartedAt.Before(timeline.APIReadyAt) || !evidence.result.FinishedAt.Before(timeline.ThawedAt) ||
		(policy.RequireAPIRevision && evidence.result.ExpectedRevision != policy.Revision) {
		return invalid
	}
	outcomes := make(map[string]reviewedOutcome, len(effects))
	for id, effect := range effects {
		outcomes[id] = reviewedOutcome{OperationID: id, Tenant: timeline.Tenant, Project: timeline.Project, Status: effect.status}
	}
	readReceipts := make(map[string]reviewedClientReceipt)
	if err := evidence.addReceipts(proof.CutoffAt, outcomes, readReceipts); err != nil {
		return invalid
	}
	archiveReceipts, valid := readRecoveryArchiveExport(exported, approved.Source, evidence.client, proof.CutoffAt)
	if !valid {
		return invalid
	}
	proofAssets := make(map[string]*string, len(proof.ExpectedOperations))
	for _, op := range proof.ExpectedOperations {
		proofAssets[op.ID] = op.AssetID
	}
	for id, receipt := range readReceipts {
		history, found := archiveReceipts[id]
		effect := effects[id]
		if !found || !receipt.matches(history) || history.ConfirmedAt.After(timeline.ThawedAt) || history.AcceptedAt.After(timeline.DisruptedAt) ||
			!history.AcceptedAt.Equal(effect.acceptedAt) || history.Account != effect.account || history.Region != effect.region ||
			history.Action != effect.action || history.ResourceKind != effect.resourceKind || history.VolumeID == nil || *history.VolumeID != effect.volumeID ||
			(*history.AssetID != "" && *history.AssetID != effect.assetID) {
			return "recovery_admission_reconciliation_archive_mismatch"
		}
		if asset := receipt.readBackAsset; asset != nil && (proofAssets[id] == nil || *proofAssets[id] != *asset || (*asset != "" && *asset != effect.assetID)) {
			return "recovery_admission_reconciliation_target_mismatch"
		}
	}
	return ""
}
