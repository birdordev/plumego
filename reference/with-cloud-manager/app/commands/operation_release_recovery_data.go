package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"time"

	"with-cloud-manager/app/models"
)

type releaseRecoveryDataCase struct {
	Plan             models.RecoveryDataPlan `json:"plan"`
	WitnessPublicKey string                  `json:"witness_public_key"`
}

func (c releaseRecoveryDataCase) valid(policy operationReleasePolicy) bool {
	return c.Plan.Valid() && validReleaseHex(c.WitnessPublicKey, ed25519.PublicKeySize) &&
		!strings.EqualFold(c.WitnessPublicKey, policy.ReviewerPublicKey)
}

type releaseRecoveryDataArchive struct {
	Evidence  releaseArtifact `json:"evidence"`
	Signature releaseArtifact `json:"signature"`
}

func (a releaseRecoveryDataArchive) valid() bool {
	return a.Evidence.valid() && a.Signature.valid()
}

func releaseRecoveryDataIssue(domain models.RecoveryDataDomain, archive releaseArchive, policy operationReleasePolicy, approved releaseRecoveryDataCase,
	files *releaseRecoveryDataArchive, rawResultSHA256 string, control recoveryDataControl, expectedPoint time.Time,
) string {
	prefix := string(domain) + "_recovery_data_"
	if files == nil {
		return prefix + "artifact_unverified"
	}
	payload, payloadOK := archive.readVerifiedWithin(files.Evidence, 8<<10)
	signature, signatureOK := archive.readVerifiedWithin(files.Signature, ed25519.SignatureSize)
	if !payloadOK || !signatureOK {
		return prefix + "artifact_unverified"
	}
	key, err := hex.DecodeString(approved.WitnessPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(key), payload, signature) {
		return prefix + "signature_unverified"
	}
	var evidence models.RecoveryDataEvidence
	if !models.DecodeUniqueJSONObject(payload, &evidence, true) || evidence.Version != models.RecoveryDataVersion {
		return prefix + "artifact_unverified"
	}
	if evidence.OperationID != control.operation || evidence.TargetID != control.target || evidence.ControlPlaneSHA256 != rawResultSHA256 ||
		!evidence.Plan.Matches(approved.Plan) {
		return prefix + "target_mismatch"
	}
	if (!expectedPoint.IsZero() && !evidence.Plan.RecoveryPoint.Equal(expectedPoint)) ||
		!evidence.ValidTimeline(control.lifecycle.Dispatch.RecordedAt, control.lifecycle.Complete.RecordedAt) ||
		evidence.CheckedAt.Before(control.checkedAt) || evidence.CheckedAt.After(policy.Until) {
		return prefix + "timeline_unverified"
	}
	return ""
}
