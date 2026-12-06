package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type releaseDatabaseRecoveryDataCase struct {
	Plan             models.DatabaseRecoveryDataPlan `json:"plan"`
	WitnessPublicKey string                          `json:"witness_public_key"`
}

func (c releaseDatabaseRecoveryDataCase) valid(policy operationReleasePolicy) bool {
	return c.Plan.Valid() && validReleaseHex(c.WitnessPublicKey, ed25519.PublicKeySize) &&
		!strings.EqualFold(c.WitnessPublicKey, policy.ReviewerPublicKey)
}

type releaseDatabaseRecoveryDataArchive struct {
	Evidence  releaseArtifact `json:"evidence"`
	Signature releaseArtifact `json:"signature"`
}

func (a releaseDatabaseRecoveryDataArchive) valid() bool {
	return a.Evidence.valid() && a.Signature.valid()
}

func releaseDatabaseRecoveryDataIssue(archive releaseArchive, policy operationReleasePolicy, approved releaseDatabaseRecoveryDataCase,
	entry operationEvidenceRecord, op operations.Operation, control operations.DatabaseRecoveryEvidenceReport,
) string {
	files := entry.DatabaseRecoveryData
	if files == nil {
		return "database_recovery_data_artifact_unverified"
	}
	payload, payloadOK := archive.readVerifiedWithin(files.Evidence, 8<<10)
	signature, signatureOK := archive.readVerifiedWithin(files.Signature, ed25519.SignatureSize)
	if !payloadOK || !signatureOK {
		return "database_recovery_data_artifact_unverified"
	}
	key, err := hex.DecodeString(approved.WitnessPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(key), payload, signature) {
		return "database_recovery_data_signature_unverified"
	}
	var evidence models.DatabaseRecoveryDataEvidence
	if !models.DecodeUniqueJSONObject(payload, &evidence, true) || evidence.Version != models.DatabaseRecoveryDataVersion {
		return "database_recovery_data_artifact_unverified"
	}
	if evidence.OperationID != op.ID || evidence.TargetID != control.Intent.TargetID || evidence.ControlPlaneSHA256 != entry.RawResult.SHA256 ||
		!evidence.Plan.Matches(approved.Plan) {
		return "database_recovery_data_target_mismatch"
	}
	restoreTime := op.DatabaseRecoveryIntent.RestoreTime
	if (!restoreTime.IsZero() && !evidence.Plan.RecoveryPoint.Equal(restoreTime)) ||
		!evidence.ValidTimeline(control.Lifecycle.Dispatch.RecordedAt, control.Lifecycle.Complete.RecordedAt) ||
		evidence.CheckedAt.Before(control.CheckedAt) || evidence.CheckedAt.After(policy.Until) {
		return "database_recovery_data_timeline_unverified"
	}
	return ""
}
