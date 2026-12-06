package commands

import (
	"crypto/sha256"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

const maximumReleaseRecoveryCases = 16

type releaseRecoveryCase struct {
	Name                    string                          `json:"name"`
	Kind                    string                          `json:"kind"`
	ConfirmedCase           string                          `json:"confirmed_case"`
	RecoveredCase           string                          `json:"recovered_case"`
	ExpectedEffectsSHA256   string                          `json:"expected_effects_sha256"`
	MaximumRecoveryPointMS  *int64                          `json:"maximum_recovery_point_lag_ms"`
	MaximumAPIRecoveryMS    int64                           `json:"maximum_api_recovery_ms"`
	MaximumReconciliationMS int64                           `json:"maximum_reconciliation_ms"`
	AdmissionCoverage       *releaseRecoveryAdmissionPolicy `json:"admission_coverage,omitempty"`
	AdmissionReconciliation *releaseRecoveryReadbackPolicy  `json:"admission_reconciliation,omitempty"`
	RequireEventContinuity  bool                            `json:"require_event_continuity,omitempty"`
	RequireLiveThawProof    bool                            `json:"require_live_thaw_proof,omitempty"`
}

type releaseRecoveryArchive struct {
	Name                    string                           `json:"name"`
	Timeline                releaseArtifact                  `json:"timeline"`
	ReceiptManifest         releaseArtifact                  `json:"receipt_manifest"`
	ReceiptReport           releaseArtifact                  `json:"receipt_report"`
	ThawProof               *releaseArtifact                 `json:"thaw_proof,omitempty"`
	AdmissionCoverage       *releaseRecoveryAdmissionArchive `json:"admission_coverage,omitempty"`
	AdmissionReconciliation *releaseRecoveryReadbackArchive  `json:"admission_reconciliation,omitempty"`
}

type releaseRecoveryTimeline struct {
	Name               string                 `json:"name"`
	Kind               string                 `json:"kind"`
	Revision           string                 `json:"revision"`
	Environment        string                 `json:"environment"`
	Tenant             string                 `json:"tenant"`
	Project            string                 `json:"project"`
	Provider           string                 `json:"provider"`
	Account            string                 `json:"account"`
	Region             string                 `json:"region"`
	ConfirmedOperation string                 `json:"confirmed_operation"`
	RecoveredOperation string                 `json:"recovered_operation"`
	FrozenAt           time.Time              `json:"writes_frozen_at"`
	RecoveryPointAt    time.Time              `json:"recovery_point_at"`
	DisruptedAt        time.Time              `json:"disrupted_at"`
	SourceFencedAt     time.Time              `json:"source_fenced_at"`
	TargetWritableAt   time.Time              `json:"target_writable_at"`
	APIReadyAt         time.Time              `json:"api_ready_at"`
	CloudReconciledAt  time.Time              `json:"cloud_reconciled_at"`
	ThawedAt           time.Time              `json:"writes_resumed_at"`
	Failures           releaseFailureCounters `json:"failures"`
	Version            int                    `json:"version"`

	EventContinuity *releaseRecoveryEventContinuity `json:"event_continuity,omitempty"`
}

type releaseRecoveryEventContinuity struct {
	ConfirmedTerminal releaseRecoveryEventAnchor `json:"confirmed_terminal"`
	RecoveredDispatch releaseRecoveryEventAnchor `json:"recovered_dispatch"`
	RecoveredTerminal releaseRecoveryEventAnchor `json:"recovered_terminal"`
}

type releaseRecoveryEventAnchor struct {
	Sequence    string `json:"sequence"`
	Fingerprint string `json:"cursor_fingerprint"`
}

func (a releaseRecoveryEventAnchor) matches(operation string, event operations.OperationEvent) bool {
	return event.Sequence > 0 && a.Sequence == strconv.FormatInt(event.Sequence, 10) &&
		a.Fingerprint == event.CursorFingerprint && a.Fingerprint == event.CursorFingerprintFor(operation)
}

type releaseRecoveryResult struct {
	Name                   string                   `json:"name"`
	Kind                   string                   `json:"kind"`
	RecoveryPointLagMS     *int64                   `json:"recovery_point_lag_ms,omitempty"`
	APIRecoveryMS          *int64                   `json:"api_recovery_ms,omitempty"`
	ReconciliationMS       *int64                   `json:"reconciliation_ms,omitempty"`
	LatestExpectedTerminal *releaseRecoveryTerminal `json:"latest_expected_terminal,omitempty"`
	AdmissionCoverage      *admissionArchiveAudit   `json:"admission_coverage,omitempty"`
	Issues                 []string                 `json:"issues"`
	Passed                 bool                     `json:"passed"`

	EventContinuityVerified         *bool `json:"event_continuity_verified,omitempty"`
	ThawProofVerified               *bool `json:"thaw_proof_verified,omitempty"`
	AdmissionReconciliationVerified *bool `json:"admission_reconciliation_verified,omitempty"`
}

type releaseRecoveryTerminal struct {
	OperationID string    `json:"operation_id"`
	RecordedAt  time.Time `json:"recorded_at"`
}

func validReleaseRecoveryPolicy(policy operationReleasePolicy) bool {
	if len(policy.Recovery) == 0 {
		return true
	}
	if len(policy.Recovery) > maximumReleaseRecoveryCases || !policy.RequireWorkerRevision {
		return false
	}
	operations := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, op := range policy.Cases {
		operations[op.Name] = op
	}
	names := make(map[string]bool, len(policy.Recovery))
	used := make(map[string]bool, len(policy.Recovery)*2)
	for _, r := range policy.Recovery {
		confirmed, recovered := operations[r.ConfirmedCase], operations[r.RecoveredCase]
		if !releaseIdentifier(r.Name) || names[r.Name] || (r.Kind != "failover" && r.Kind != "pitr") ||
			r.ConfirmedCase == r.RecoveredCase || used[r.ConfirmedCase] || used[r.RecoveredCase] ||
			confirmed.ExpectedStatus != "succeeded" || recovered.ExpectedStatus != "succeeded" ||
			confirmed.Provider != recovered.Provider || confirmed.Account != recovered.Account || confirmed.Region != recovered.Region ||
			!validReleaseHex(r.ExpectedEffectsSHA256, sha256.Size) || r.MaximumRecoveryPointMS == nil || *r.MaximumRecoveryPointMS < 0 ||
			r.MaximumAPIRecoveryMS <= 0 || r.MaximumReconciliationMS <= 0 ||
			(r.AdmissionCoverage != nil && !r.AdmissionCoverage.valid()) ||
			(r.AdmissionReconciliation != nil && (!r.RequireLiveThawProof || !r.AdmissionReconciliation.valid())) {
			return false
		}
		names[r.Name] = true
		used[r.ConfirmedCase], used[r.RecoveredCase] = true, true
	}
	return true
}

func validReleaseRecoveryArchive(cases []releaseRecoveryCase, files []releaseRecoveryArchive) bool {
	if len(cases) != len(files) {
		return false
	}
	names := make(map[string]releaseRecoveryCase, len(cases))
	for _, c := range cases {
		names[c.Name] = c
	}
	paths := make(map[string]bool, len(files)*3)
	for _, file := range files {
		approved, known := names[file.Name]
		if !known || (approved.AdmissionCoverage != nil) != (file.AdmissionCoverage != nil) ||
			(approved.AdmissionReconciliation != nil) != (file.AdmissionReconciliation != nil) ||
			approved.RequireLiveThawProof != (file.ThawProof != nil) {
			return false
		}
		delete(names, file.Name)
		artifacts := []releaseArtifact{file.Timeline, file.ReceiptManifest, file.ReceiptReport}
		if file.ThawProof != nil {
			artifacts = append(artifacts, *file.ThawProof)
		}
		if file.AdmissionCoverage != nil {
			artifacts = append(artifacts, file.AdmissionCoverage.Workload, file.AdmissionCoverage.ClientReport, file.AdmissionCoverage.ArchiveExport)
		}
		if file.AdmissionReconciliation != nil {
			artifacts = append(artifacts, file.AdmissionReconciliation.artifacts()...)
		}
		for _, artifact := range artifacts {
			if !artifact.valid() || paths[artifact.Path] {
				return false
			}
			paths[artifact.Path] = true
		}
	}
	return true
}

func verifyReleaseRecovery(archive releaseArchive, policy operationReleasePolicy, c releaseRecoveryCase, files []releaseRecoveryArchive,
	records map[string]operationEvidenceRecord, verified map[string]releaseVerifiedOperation, snapshot *operations.ProjectRolloutSnapshot,
) releaseRecoveryResult {
	result := releaseRecoveryResult{Name: c.Name, Kind: c.Kind, Issues: []string{}}
	index := slices.IndexFunc(files, func(file releaseRecoveryArchive) bool { return file.Name == c.Name })
	file := files[index]
	timelineData, timelineOK := archive.readVerified(file.Timeline)
	var timeline releaseRecoveryTimeline
	if !timelineOK || !models.DecodeUniqueJSONObject(timelineData, &timeline, true) || !timeline.matches(policy, c, records) {
		result.Issues = append(result.Issues, "recovery_timeline_unverified")
		return result
	}
	confirmed, recovered := verified[c.ConfirmedCase], verified[c.RecoveredCase]
	if !timeline.matchesLedger(confirmed, recovered) {
		result.Issues = append(result.Issues, "recovery_operation_unverified")
	}
	if c.RequireEventContinuity || timeline.EventContinuity != nil {
		issues := timeline.EventContinuity.issues(confirmed, recovered)
		verified := len(issues) == 0
		result.EventContinuityVerified = &verified
		result.Issues = append(result.Issues, issues...)
	}
	for _, counter := range timeline.Failures.counters() {
		if counter.value == nil || *counter.value != 0 {
			result.Issues = append(result.Issues, counter.name)
		}
	}
	pointLag := timeline.DisruptedAt.Sub(timeline.RecoveryPointAt)
	apiRecovery := timeline.APIReadyAt.Sub(timeline.DisruptedAt)
	reconciliation := timeline.CloudReconciledAt.Sub(timeline.APIReadyAt)
	pointMS, apiMS, reconciliationMS := ceilDurationMS(pointLag), ceilDurationMS(apiRecovery), ceilDurationMS(reconciliation)
	result.RecoveryPointLagMS, result.APIRecoveryMS, result.ReconciliationMS = &pointMS, &apiMS, &reconciliationMS
	if pointMS > *c.MaximumRecoveryPointMS {
		result.Issues = append(result.Issues, "recovery_point_threshold_failed")
	}
	if apiMS > c.MaximumAPIRecoveryMS {
		result.Issues = append(result.Issues, "recovery_api_threshold_failed")
	}
	if reconciliationMS > c.MaximumReconciliationMS {
		result.Issues = append(result.Issues, "recovery_reconciliation_threshold_failed")
	}
	representatives := map[string]releaseVerifiedOperation{timeline.ConfirmedOperation: confirmed, timeline.RecoveredOperation: recovered}
	expected := verifiedRecoveryReceipts(archive, file, timeline, c.ExpectedEffectsSHA256, representatives)
	if expected == nil {
		result.Issues = append(result.Issues, "recovery_receipts_unverified")
	} else {
		var latest releaseRecoveryTerminal
		for id, effect := range expected {
			if effect.terminalAt.After(latest.RecordedAt) ||
				(effect.terminalAt.Equal(latest.RecordedAt) && id < latest.OperationID) {
				latest = releaseRecoveryTerminal{OperationID: id, RecordedAt: effect.terminalAt}
			}
		}
		result.LatestExpectedTerminal = &latest
		if latest.RecordedAt.After(timeline.CloudReconciledAt) {
			result.Issues = append(result.Issues, "recovery_completion_before_expected_terminal")
		}
	}
	if c.AdmissionCoverage != nil && expected != nil {
		var issue string
		result.AdmissionCoverage, issue = verifyRecoveryAdmission(archive, policy, timeline, *c.AdmissionCoverage, *file.AdmissionCoverage, expected)
		if issue != "" {
			result.Issues = append(result.Issues, issue)
		}
	}
	if c.RequireLiveThawProof {
		proof, issue := verifyLiveThawProof(archive, *file.ThawProof, timeline, snapshot, expected)
		if c.AdmissionReconciliation != nil || (proof != nil && len(proof.AdmissionReconciliationSHA256) > 0) {
			readbackIssue := "recovery_admission_reconciliation_unverified"
			if proof != nil && c.AdmissionReconciliation == nil {
				readbackIssue = "recovery_admission_reconciliation_required"
			} else if proof != nil {
				readbackIssue = verifyReleaseRecoveryReadback(archive, policy, timeline, *c.AdmissionReconciliation, *file.AdmissionReconciliation, *proof, expected)
			}
			passed := readbackIssue == ""
			result.AdmissionReconciliationVerified = &passed
			if !passed {
				result.Issues = append(result.Issues, readbackIssue)
			}
		}
		if issue == "" && c.AdmissionCoverage != nil && c.AdmissionCoverage.RequireClientReceiptBinding {
			coverage := result.AdmissionCoverage
			switch {
			case coverage == nil || !coverage.Passed || coverage.clientReportObjectSHA256 == "":
				issue = "recovery_thaw_client_report_unverified"
			case !slices.Contains(proof.ClientReportSHA256, coverage.clientReportObjectSHA256):
				issue = "recovery_thaw_client_report_mismatch"
			}
		}
		passed := issue == "" && (result.AdmissionReconciliationVerified == nil || *result.AdmissionReconciliationVerified)
		result.ThawProofVerified = &passed
		if issue != "" {
			result.Issues = append(result.Issues, issue)
		}
	}
	result.Passed = len(result.Issues) == 0
	return result
}

func verifyLiveThawProof(archive releaseArchive, artifact releaseArtifact, timeline releaseRecoveryTimeline,
	snapshot *operations.ProjectRolloutSnapshot, effects map[string]verifiedRecoveryEffect,
) (*operations.RecoveryProof, string) {
	data, verified := archive.readVerified(artifact)
	var proof operations.RecoveryProof
	if !verified || !models.DecodeUniqueJSONObject(data, &proof, true) || proof.Validate() != nil || proof.CutoffAt.After(timeline.ThawedAt) {
		return nil, "recovery_thaw_proof_unverified"
	}
	if snapshot == nil || snapshot.Recovery == nil || snapshot.Recovery.Frozen || snapshot.Recovery.Generation != proof.Generation ||
		!snapshot.Recovery.ThawedAt.Equal(timeline.ThawedAt) || snapshot.ThawProofSHA256 != artifact.SHA256 {
		return nil, "recovery_live_thaw_mismatch"
	}
	if !snapshot.RecoveryFrozenAt.Equal(timeline.FrozenAt) || !snapshot.RecoveryCutoffAt.Equal(proof.CutoffAt) {
		return nil, "recovery_live_freeze_mismatch"
	}
	matched := 0
	for _, item := range proof.ExpectedOperations {
		effect, approved := effects[item.ID]
		if !approved {
			continue
		}
		if item.Tenant != timeline.Tenant || item.Project != timeline.Project || item.Account != effect.account || item.Region != effect.region ||
			item.Action != effect.action || item.Status != effect.status || item.ResourceKind != effect.resourceKind ||
			!item.AcceptedAt.Equal(effect.acceptedAt) || item.AssetID == nil || item.VolumeID == nil || *item.VolumeID != effect.volumeID ||
			(*item.AssetID != "" && *item.AssetID != effect.assetID) {
			return nil, "recovery_thaw_effect_mismatch"
		}
		matched++
	}
	if len(effects) == 0 || matched != len(effects) {
		return nil, "recovery_thaw_effect_mismatch"
	}
	return &proof, ""
}

func ceilDurationMS(d time.Duration) int64 {
	milliseconds := d.Milliseconds()
	if d%time.Millisecond != 0 {
		milliseconds++
	}
	return milliseconds
}

func (r releaseRecoveryTimeline) matches(policy operationReleasePolicy, c releaseRecoveryCase, records map[string]operationEvidenceRecord) bool {
	if r.Version != 1 || r.Name != c.Name || r.Kind != c.Kind || r.Revision != policy.Revision || r.Environment != policy.Environment ||
		r.Tenant != policy.Tenant || r.Project != policy.Project || r.ConfirmedOperation != records[c.ConfirmedCase].Operation ||
		r.RecoveredOperation != records[c.RecoveredCase].Operation || r.RecoveryPointAt.Before(policy.From) || r.FrozenAt.Before(policy.From) ||
		r.RecoveryPointAt.After(r.DisruptedAt) || r.ThawedAt.After(policy.Until) {
		return false
	}
	index := slices.IndexFunc(policy.Cases, func(op operationReleaseCase) bool { return op.Name == c.RecoveredCase })
	scope := policy.Cases[index]
	return r.Provider == scope.Provider && r.Account == scope.Account && r.Region == scope.Region &&
		!r.DisruptedAt.Before(r.FrozenAt) && !r.SourceFencedAt.Before(r.DisruptedAt) && r.SourceFencedAt.Before(r.TargetWritableAt) &&
		!r.APIReadyAt.Before(r.TargetWritableAt) && !r.CloudReconciledAt.Before(r.APIReadyAt) && r.CloudReconciledAt.Before(r.ThawedAt)
}

func (r releaseRecoveryTimeline) matchesLedger(confirmed, recovered releaseVerifiedOperation) bool {
	confirmedDispatch, confirmedTerminal := confirmed.dispatchEvent.RecordedAt, confirmed.terminalEvent.RecordedAt
	recoveredDispatch, recoveredTerminal := recovered.dispatchEvent.RecordedAt, recovered.terminalEvent.RecordedAt
	return !confirmedDispatch.IsZero() && !confirmedDispatch.After(confirmedTerminal) &&
		!confirmedTerminal.After(r.RecoveryPointAt) &&
		!recoveredDispatch.IsZero() && !recoveredDispatch.After(r.RecoveryPointAt) && !recovered.operation.DispatchReplayed &&
		recovered.operation.OutcomeReason != "" && recovered.operation.OutcomeReason != "manual_review" &&
		!recoveredTerminal.Before(r.APIReadyAt) && !recoveredTerminal.After(r.CloudReconciledAt)
}

func (c *releaseRecoveryEventContinuity) issues(confirmed, recovered releaseVerifiedOperation) []string {
	if c == nil {
		return []string{"recovery_event_continuity_missing"}
	}
	var issues []string
	if !c.ConfirmedTerminal.matches(confirmed.operation.ID, confirmed.terminalEvent) {
		issues = append(issues, "recovery_confirmed_terminal_event_unverified")
	}
	if !c.RecoveredDispatch.matches(recovered.operation.ID, recovered.dispatchEvent) {
		issues = append(issues, "recovery_dispatch_event_unverified")
	}
	if !c.RecoveredTerminal.matches(recovered.operation.ID, recovered.terminalEvent) {
		issues = append(issues, "recovery_settlement_event_unverified")
	}
	return issues
}
