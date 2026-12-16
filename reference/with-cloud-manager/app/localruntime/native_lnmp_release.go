package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

const resumeNativeLNMPReload = "resume-nginx-reload"

func (p OperationPlan) nativeReloadPending(state string) bool {
	if state != delivery.NativeLNMPReloadPending || p.Kind != nativeLNMPReleaseKind || !p.validNativeLNMPRelease() {
		return false
	}
	plan, err := delivery.ParseNativeLNMPApproval(p.Manifest, p.Version, p.Action)
	return err == nil && plan.Mode == "reload" && plan.RequireReadinessEvidence
}

func (op Operation) nativeReloadInterrupted() bool {
	return op.WriteAuthorizedAt != nil && op.Receipt != nil && op.Receipt.Status == operationUncertain &&
		op.Receipt.SHA256 == op.Plan.SHA256 && op.Plan.nativeReloadPending(op.Receipt.State)
}

const nativeLNMPReleaseKind = "site-native-lnmp-release"

func PlanNativeLNMPRelease(ctx context.Context, path, action string) (OperationPlan, error) {
	intent, err := delivery.PlanNativeLNMPApproval(ctx, path, action)
	if err != nil {
		return OperationPlan{}, err
	}
	return nativeLNMPPlan(intent)
}

func nativeLNMPPlan(intent delivery.NativeLNMPApproval) (OperationPlan, error) {
	manifest, err := delivery.ParseNativeLNMPApproval(intent.Manifest, intent.Version, intent.Action)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: nativeLNMPReleaseKind, Target: intent.Site, Version: intent.Version, Action: intent.Action,
		SHA256: intent.SHA256, BaselineSHA256: intent.BaselineSHA256, ArtifactSHA256: manifest.CandidateSHA,
		Manifest: intent.Manifest}, nil
}

func (p OperationPlan) validNativeLNMPRelease() bool {
	manifest, err := delivery.ParseNativeLNMPApproval(p.Manifest, p.Version, p.Action)
	return err == nil && validSHA(p.BaselineSHA256) && p.ArtifactSHA256 == manifest.CandidateSHA &&
		p.Resource == "" && p.Generation == "" && p.Source == "" && p.Origin == "" && p.Size == 0 &&
		p.SHA256 == delivery.NativeLNMPApprovalFingerprint(p.Target, p.Version, p.Action, p.BaselineSHA256, p.Manifest)
}

func nativeLNMPReleaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, *delivery.NativeLNMPReleaseEvidence, error) {
	plan := op.Plan
	if !plan.validNativeLNMPRelease() {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	manifest, err := delivery.ParseNativeLNMPApproval(plan.Manifest, plan.Version, plan.Action)
	if err != nil {
		return "", false, nil, operationError("plan", err)
	}
	var match string
	for _, path := range cfg.NativeLNMPReleases {
		var profile delivery.NativeLNMPReleaseProfile
		if err := delivery.DecodeFile(path, &profile); err != nil {
			return "", false, nil, operationError("profile", err)
		}
		if profile.Candidate.SHA256 != manifest.CandidateSHA || (profile.Current == nil) != (manifest.CurrentSHA == "") ||
			profile.Current != nil && profile.Current.SHA256 != manifest.CurrentSHA ||
			profile.ReloadNginx != (manifest.Mode == "reload") {
			continue
		}
		if match != "" {
			return "", false, nil, operationError("profile", ErrConflict)
		}
		match = path
	}
	if match == "" {
		return "", false, nil, operationError("profile", ErrMissing)
	}
	approval := delivery.NativeLNMPApproval{
		Site: plan.Target, Version: plan.Version, Action: plan.Action, SHA256: plan.SHA256, BaselineSHA256: plan.BaselineSHA256,
		Manifest: plan.Manifest,
	}
	var state string
	var wrote bool
	var evidence *delivery.NativeLNMPReleaseEvidence
	if execute && op.nativeReloadInterrupted() {
		state, wrote, evidence, err = delivery.ResumeNativeLNMPReload(ctx, match, approval, gate)
	} else {
		state, wrote, evidence, err = delivery.ExecuteNativeLNMPApproval(ctx, match, approval, execute, gate)
	}
	var phase *delivery.OperationPhaseError
	if err != nil && !errors.As(err, &phase) {
		name := "release"
		if state == "rollback_failed" {
			name = "rollback"
		}
		err = operationError(name, err)
	}
	return state, wrote, evidence, err
}

func (p OperationPlan) acceptsNativeLNMPReleaseEvidence(receipt OperationReceipt) bool {
	evidence := receipt.NativeLNMPRelease
	if p.Kind != nativeLNMPReleaseKind {
		return evidence == nil
	}
	manifest, err := delivery.ParseNativeLNMPApproval(p.Manifest, p.Version, p.Action)
	if err != nil {
		return false
	}
	if receipt.State == delivery.NativeLNMPInstallAbsent {
		return manifest.RequireWithdrawalEvidence && receipt.Status == operationRejected && evidence != nil &&
			evidence.UnitsWithdrawn && evidence.Version == p.Version && evidence.ArtifactSHA256 == manifest.CandidateSHA &&
			evidence.RuntimeSHA256 == p.BaselineSHA256 && evidence.NginxRevision == ""
	}
	if manifest.RequireWithdrawalEvidence && receipt.State == "rolled_back" {
		return false
	}
	if evidence == nil {
		if receipt.State == delivery.NativeLNMPPreviousActive {
			return false
		}
		return !manifest.RequireReadinessEvidence || (receipt.Status != operationSucceeded &&
			(receipt.State != "rolled_back" || manifest.CurrentVersion == ""))
	}
	if evidence.UnitsWithdrawn || !validSHA(evidence.RuntimeSHA256) || (evidence.NginxRevision != "" && !validSHA(evidence.NginxRevision)) ||
		(manifest.Mode == "reload" && (evidence.NginxRevision == "" ||
			(!evidence.ObservationOnly && evidence.RuntimeSHA256 != p.BaselineSHA256))) {
		return false
	}
	if receipt.Status == operationSucceeded && receipt.State == "active" {
		return evidence.Version == p.Version && evidence.ArtifactSHA256 == manifest.CandidateSHA
	}
	if receipt.State == delivery.NativeLNMPPreviousActive {
		return manifest.RequireReadinessEvidence && receipt.Status == operationRejected && evidence.ObservationOnly &&
			manifest.CurrentVersion != "" && evidence.Version == manifest.CurrentVersion && evidence.ArtifactSHA256 == manifest.CurrentSHA &&
			(manifest.Mode != "reload" || evidence.RuntimeSHA256 == p.BaselineSHA256)
	}
	return receipt.Status == operationRejected && receipt.State == "rolled_back" && !evidence.ObservationOnly &&
		manifest.CurrentVersion != "" && evidence.Version == manifest.CurrentVersion && evidence.ArtifactSHA256 == manifest.CurrentSHA
}
