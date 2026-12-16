package delivery

import (
	"context"
	"errors"
	"os"
)

const (
	NativeLNMPReloadPending  = "nginx_reload_pending"
	NativeLNMPInstallAbsent  = "install_absent"
	NativeLNMPPreviousActive = "previous_release_active"
)

// NativeLNMPReleaseEvidence 记录实际通过就绪检查的版本和运行代次摘要。
type NativeLNMPReleaseEvidence struct {
	Version         string `json:"version"`
	ArtifactSHA256  string `json:"artifact_sha256"`
	RuntimeSHA256   string `json:"runtime_sha256"`
	NginxRevision   string `json:"nginx_revision,omitempty"`
	ObservationOnly bool   `json:"observation_only,omitempty"`
	UnitsWithdrawn  bool   `json:"units_withdrawn,omitempty"`
}

func (r nativeLNMPRelease) withdrawalEvidence(ctx context.Context, units *os.Root, artifact, approvedBaseline string, observe bool) (*NativeLNMPReleaseEvidence, error) {
	if err := r.verifyWithdrawnUnits(ctx, units); err != nil {
		return nil, err
	}
	baseline, err := nativeLNMPBootBaseline("")
	if err != nil || baseline != approvedBaseline {
		return nil, errors.Join(errLNMPRelease, err)
	}
	return &NativeLNMPReleaseEvidence{Version: r.site.Version, ArtifactSHA256: artifact,
		RuntimeSHA256: baseline, ObservationOnly: observe, UnitsWithdrawn: true}, nil
}

func (r nativeLNMPRelease) verifyWithdrawnUnits(ctx context.Context, units *os.Root) error {
	if len(r.units) != 3 {
		return errLNMPRelease
	}
	if err := verifyLNMPUnitBaseline(units, r.units, nil); err != nil {
		return err
	}
	for _, unit := range r.units {
		fields, err := lnmpUnitRuntimeFields(ctx, unit)
		if err != nil || !withdrawnLNMPUnit(fields) {
			return errors.Join(errLNMPRelease, err)
		}
	}
	return verifyLNMPUnitBaseline(units, r.units, nil)
}

func withdrawnLNMPUnit(fields map[string]string) bool {
	return fields["LoadState"] == "not-found" && fields["ActiveState"] == "inactive" && fields["SubState"] == "dead" &&
		fields["FragmentPath"] == "" && fields["DropInPaths"] == "" && fields["Job"] == "" && fields["NeedDaemonReload"] == "no"
}

func (r nativeLNMPRelease) evidence(ctx context.Context, units *os.Root, artifact string, observe bool) (*NativeLNMPReleaseEvidence, error) {
	invocations, err := r.verifyActiveInvocations(ctx, units)
	if err != nil {
		return nil, err
	}
	runtime, err := nativeLNMPBootBaseline(invocations)
	if err != nil {
		return nil, err
	}
	evidence := NativeLNMPReleaseEvidence{
		Version: r.site.Version, ArtifactSHA256: artifact, RuntimeSHA256: runtime, ObservationOnly: observe,
	}
	if r.site.NginxReload {
		evidence.NginxRevision = r.site.nginxRevision()
	}
	return &evidence, nil
}

func (p NativeLNMPReleaseProfile) observeApproval(ctx context.Context, units *os.Root, candidate, previous nativeLNMPRelease,
	plan NativeLNMPApprovalPlan, approvedBaseline string,
) (string, *NativeLNMPReleaseEvidence, error) {
	evidence, candidateErr := candidate.evidence(ctx, units, p.Candidate.SHA256, true)
	if candidateErr == nil {
		return "active", evidence, nil
	}
	if plan.RequireWithdrawalEvidence {
		evidence, err := candidate.withdrawalEvidence(ctx, units, p.Candidate.SHA256, approvedBaseline, true)
		if err != nil {
			return "", nil, errors.Join(candidateErr, err)
		}
		return NativeLNMPInstallAbsent, evidence, nil
	}
	if !plan.RequireReadinessEvidence || p.Current == nil {
		return "", nil, candidateErr
	}
	evidence, err := previous.evidence(ctx, units, p.Current.SHA256, true)
	if err != nil && p.ReloadNginx {
		control := lnmpNginxControl{invocations: lnmpInvocations}
		baseline, started, resumeErr := control.resumeBaseline(ctx, units, candidate, previous)
		if resumeErr == nil && started && baseline.digest == approvedBaseline {
			return NativeLNMPReloadPending, nil, nil
		}
		return "", nil, errors.Join(errLNMPRelease, candidateErr, err, resumeErr)
	}
	if err != nil || p.ReloadNginx && evidence.RuntimeSHA256 != approvedBaseline {
		return "", nil, errors.Join(errLNMPRelease, candidateErr, err)
	}
	return NativeLNMPPreviousActive, evidence, nil
}
