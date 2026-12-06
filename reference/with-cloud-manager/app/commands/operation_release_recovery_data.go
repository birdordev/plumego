package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"time"

	"with-cloud-manager/app/models"
)

type releaseRecoveryDataCase struct {
	Plan                        models.RecoveryDataPlan `json:"plan"`
	WitnessPublicKey            string                  `json:"witness_public_key"`
	MaxDispatchToCompletionMS   int64                   `json:"max_dispatch_to_completion_ms"`
	MaxDispatchToTargetSampleMS int64                   `json:"max_dispatch_to_target_sample_ms"`
}

func (c releaseRecoveryDataCase) valid(policy operationReleasePolicy) bool {
	return c.MaxDispatchToCompletionMS > 0 && c.MaxDispatchToTargetSampleMS > 0 &&
		c.Plan.Valid() && validReleaseHex(c.WitnessPublicKey, ed25519.PublicKeySize) &&
		!strings.EqualFold(c.WitnessPublicKey, policy.ReviewerPublicKey)
}

type releaseRecoveryTimings struct {
	DispatchToCompletionMS   int64 `json:"dispatch_to_completion_ms"`
	DispatchToTargetSampleMS int64 `json:"dispatch_to_target_sample_ms"`
}

type releaseRecoveryDataArchive struct {
	Evidence  releaseArtifact `json:"evidence"`
	Signature releaseArtifact `json:"signature"`
}

func (a releaseRecoveryDataArchive) valid() bool {
	return a.Evidence.valid() && a.Signature.valid()
}

func verifyReleaseRecoveryData(domain models.RecoveryDataDomain, archive releaseArchive, policy operationReleasePolicy, approved releaseRecoveryDataCase,
	files *releaseRecoveryDataArchive, rawResultSHA256 string, control recoveryDataControl, verified releaseVerifiedOperation, expectedPoint time.Time,
) (*releaseRecoveryTimings, string) {
	prefix := string(domain) + "_recovery_data_"
	if files == nil {
		return nil, prefix + "artifact_unverified"
	}
	payload, payloadOK := archive.readVerifiedWithin(files.Evidence, 8<<10)
	signature, signatureOK := archive.readVerifiedWithin(files.Signature, ed25519.SignatureSize)
	if !payloadOK || !signatureOK {
		return nil, prefix + "artifact_unverified"
	}
	key, err := hex.DecodeString(approved.WitnessPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(key), payload, signature) {
		return nil, prefix + "signature_unverified"
	}
	var evidence models.RecoveryDataEvidence
	if !models.DecodeUniqueJSONObject(payload, &evidence, true) || evidence.Version != models.RecoveryDataVersion {
		return nil, prefix + "artifact_unverified"
	}
	if evidence.OperationID != control.operation || evidence.TargetID != control.target || evidence.ControlPlaneSHA256 != rawResultSHA256 ||
		!evidence.Plan.Matches(approved.Plan) {
		return nil, prefix + "target_mismatch"
	}
	dispatch, complete := verified.dispatchEvent.RecordedAt, verified.terminalEvent.RecordedAt
	if (!expectedPoint.IsZero() && !evidence.Plan.RecoveryPoint.Equal(expectedPoint)) ||
		!evidence.ValidTimeline(dispatch, complete) ||
		evidence.CheckedAt.Before(control.checkedAt) || evidence.CheckedAt.After(policy.Until) {
		return nil, prefix + "timeline_unverified"
	}
	timings := &releaseRecoveryTimings{
		DispatchToCompletionMS:   ceilDurationMS(complete.Sub(dispatch)),
		DispatchToTargetSampleMS: ceilDurationMS(evidence.TargetCapturedAt.Sub(dispatch)),
	}
	if timings.DispatchToCompletionMS > approved.MaxDispatchToCompletionMS {
		return timings, prefix + "completion_budget_exceeded"
	}
	if timings.DispatchToTargetSampleMS > approved.MaxDispatchToTargetSampleMS {
		return timings, prefix + "target_sample_budget_exceeded"
	}
	return timings, ""
}
