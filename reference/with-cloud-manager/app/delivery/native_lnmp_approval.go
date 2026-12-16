package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
)

type NativeLNMPApprovalPlan struct {
	HostSHA256                string               `json:"host_sha256"`
	CandidateSHA              string               `json:"candidate_sha256"`
	CurrentSHA                string               `json:"current_sha256,omitempty"`
	CurrentVersion            string               `json:"current_version,omitempty"`
	Mode                      string               `json:"mode"`
	CatalogGeneration         string               `json:"catalog_generation,omitempty"`
	ConfigDiff                NativeLNMPConfigDiff `json:"config_diff,omitzero"`
	RequireReadinessEvidence  bool                 `json:"require_readiness_evidence,omitempty"`
	RequireWithdrawalEvidence bool                 `json:"require_withdrawal_evidence,omitempty"`
}

type NativeLNMPApproval struct {
	Site, Version, Action, SHA256, BaselineSHA256, Manifest string
}

func ParseNativeLNMPApproval(raw string, version, action string) (NativeLNMPApprovalPlan, error) {
	var plan NativeLNMPApprovalPlan
	if len(raw) > 2048 {
		return plan, errLNMPRelease
	}
	if err := decodeSiteJSON([]byte(raw), &plan); err != nil {
		return plan, err
	}
	if !plan.valid(version, action) {
		return plan, errLNMPRelease
	}
	body, err := json.Marshal(plan)
	if err != nil || string(body) != raw {
		return plan, errors.Join(errLNMPRelease, err)
	}
	return plan, nil
}

func (plan NativeLNMPApprovalPlan) valid(version, action string) bool {
	if !versionPattern.MatchString(version) || action != "deploy" && action != "rollback" ||
		plan.RequireWithdrawalEvidence && (!plan.RequireReadinessEvidence || plan.Mode != "install") ||
		plan.CatalogGeneration != "" && !hexDigestPattern.MatchString(plan.CatalogGeneration) ||
		!hexDigestPattern.MatchString(plan.HostSHA256) || !hexDigestPattern.MatchString(plan.CandidateSHA) ||
		plan.CurrentVersion == version {
		return false
	}
	switch plan.Mode {
	case "install":
		if plan.CurrentVersion != "" || plan.CurrentSHA != "" || action != "deploy" {
			return false
		}
	case "restart", "reload":
		if !versionPattern.MatchString(plan.CurrentVersion) || !hexDigestPattern.MatchString(plan.CurrentSHA) {
			return false
		}
	default:
		return false
	}
	return true
}

func NativeLNMPApprovalFingerprint(site, version, action, baseline, manifest string) string {
	return sum([]byte(strings.Join([]string{"native-lnmp-approval-v1", site, version, action, baseline, manifest}, "\x00")))
}

type lnmpApprovalMode uint8

const (
	lnmpReadOnly lnmpApprovalMode = iota
	lnmpExecute
	lnmpResumeReload
)

func PlanNativeLNMPApproval(ctx context.Context, path, action string) (NativeLNMPApproval, error) {
	approval, _, _, _, err := runNativeLNMPApproval(ctx, path, action, "", nil, nil, lnmpReadOnly, nil)
	return approval, err
}

func ExecuteNativeLNMPApproval(ctx context.Context, path string, approval NativeLNMPApproval, execute bool,
	authorize func(context.Context) error,
) (string, bool, *NativeLNMPReleaseEvidence, error) {
	manifest, err := ParseNativeLNMPApproval(approval.Manifest, approval.Version, approval.Action)
	if err != nil {
		return "", false, nil, err
	}
	mode := lnmpReadOnly
	if execute {
		mode = lnmpExecute
	}
	_, state, wrote, evidence, err := runNativeLNMPApproval(ctx, path, approval.Action, manifest.CatalogGeneration,
		&approval, &manifest, mode, authorize)
	return state, wrote, evidence, err
}

// ResumeNativeLNMPReload 只允许独立审批后续办已开始切换的配置。
func ResumeNativeLNMPReload(ctx context.Context, path string, approval NativeLNMPApproval,
	authorize func(context.Context) error,
) (string, bool, *NativeLNMPReleaseEvidence, error) {
	manifest, err := ParseNativeLNMPApproval(approval.Manifest, approval.Version, approval.Action)
	if err != nil || manifest.Mode != "reload" || !manifest.RequireReadinessEvidence {
		return "", false, nil, errors.Join(errLNMPRelease, err)
	}
	_, state, wrote, evidence, err := runNativeLNMPApproval(ctx, path, approval.Action, manifest.CatalogGeneration,
		&approval, &manifest, lnmpResumeReload, authorize)
	return state, wrote, evidence, err
}

func runNativeLNMPApproval(ctx context.Context, path, action, catalogGeneration string, approved *NativeLNMPApproval,
	approvedPlan *NativeLNMPApprovalPlan, mode lnmpApprovalMode,
	authorize func(context.Context) error,
) (_ NativeLNMPApproval, _ string, _ bool, _ *NativeLNMPReleaseEvidence, retErr error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return NativeLNMPApproval{}, "", false, nil, errLNMPRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var profile NativeLNMPReleaseProfile
	if err := DecodeFile(path, &profile); err != nil {
		return NativeLNMPApproval{}, "", false, nil, err
	}
	candidate, previous, err := profile.load(ctx)
	if err != nil {
		return NativeLNMPApproval{}, "", false, nil, err
	}
	intent, err := profile.approval(candidate, previous, action, catalogGeneration, approvedPlan)
	if err != nil {
		return intent, "", false, nil, err
	}
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return intent, "", false, nil, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	if approved != nil {
		intent.bind(approved.BaselineSHA256)
		if intent != *approved {
			return intent, "", false, nil, errLNMPRelease
		}
		if mode == lnmpReadOnly {
			state, evidence, err := profile.observeApproval(ctx, units, candidate, previous, *approvedPlan, approved.BaselineSHA256)
			return intent, state, false, evidence, err
		}
	}
	baselineForExecution := func() (nativeLNMPRuntimeBaseline, error) {
		if mode != lnmpResumeReload {
			return nativeLNMPBaseline(ctx, units, candidate, previous)
		}
		control := lnmpNginxControl{invocations: lnmpInvocations}
		baseline, started, err := control.resumeBaseline(ctx, units, candidate, previous)
		if !started {
			return baseline, errors.Join(errLNMPRelease, err)
		}
		return baseline, err
	}
	baseline, err := baselineForExecution()
	if err != nil {
		return intent, "", false, nil, err
	}
	intent.bind(baseline.digest)
	if approved == nil {
		if _, err := profile.apply(ctx, units, candidate, previous, baseline.invocations, false); err != nil {
			return intent, "", false, nil, err
		}
		return intent, "planned", false, nil, nil
	}
	if intent != *approved || authorize == nil {
		return intent, "", false, nil, errLNMPRelease
	}
	if _, err := profile.apply(ctx, units, candidate, previous, baseline.invocations, false); err != nil {
		return intent, "", false, nil, err
	}
	if err := authorize(ctx); err != nil {
		return intent, "", false, nil, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	latest, err := baselineForExecution()
	if err != nil || latest != baseline {
		return intent, "", false, nil, &OperationPhaseError{Phase: "preflight", Err: errors.Join(errLNMPRelease, err)}
	}
	state, err := profile.apply(ctx, units, candidate, previous, baseline.invocations, true)
	observed, artifact := candidate, profile.Candidate.SHA256
	switch state {
	case "active":
	case "rolled_back":
		// 回退已经结束，允许在原执行上下文取消后做一次限时只读核验。
		rollbackCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		if profile.Current == nil {
			if !approvedPlan.RequireWithdrawalEvidence {
				return intent, state, true, nil, err
			}
			evidence, withdrawalErr := candidate.withdrawalEvidence(rollbackCtx, units, profile.Candidate.SHA256, approved.BaselineSHA256, false)
			if withdrawalErr != nil {
				return intent, "", true, nil, errors.Join(err, withdrawalErr)
			}
			return intent, NativeLNMPInstallAbsent, true, evidence, err
		}
		observed, artifact = previous, profile.Current.SHA256
		ctx = rollbackCtx
	default:
		return intent, state, true, nil, err
	}
	evidence, verifyErr := observed.evidence(ctx, units, artifact, false)
	if verifyErr != nil {
		return intent, "", true, nil, errors.Join(err, verifyErr)
	}
	if profile.ReloadNginx && evidence.RuntimeSHA256 != approved.BaselineSHA256 {
		return intent, "", true, nil, errors.Join(err, errLNMPRelease)
	}
	return intent, state, true, evidence, err
}

func (p NativeLNMPReleaseProfile) approval(candidate, previous nativeLNMPRelease, action, generation string, approved *NativeLNMPApprovalPlan) (NativeLNMPApproval, error) {
	intent := NativeLNMPApproval{Site: candidate.site.Name, Version: candidate.site.Version, Action: action}
	plan, err := p.describeApproval(candidate.site, previous.site)
	if err != nil {
		return intent, err
	}
	if generation != "" {
		current, err := p.consoleGeneration()
		if err != nil || current != generation || !slices.Contains(p.ConsoleActions, action) {
			return intent, errors.Join(errLNMPRelease, err)
		}
		plan.CatalogGeneration = generation
	}
	if approved != nil {
		if approved.ConfigDiff == (NativeLNMPConfigDiff{}) {
			plan.ConfigDiff = NativeLNMPConfigDiff{}
		}
		plan.RequireReadinessEvidence = approved.RequireReadinessEvidence
		plan.RequireWithdrawalEvidence = approved.RequireWithdrawalEvidence
	}
	if !plan.valid(intent.Version, action) {
		return intent, errLNMPRelease
	}
	body, err := json.Marshal(plan)
	if err != nil {
		return intent, err
	}
	intent.Manifest = string(body)
	return intent, nil
}

func (p NativeLNMPReleaseProfile) describeApproval(candidate, previous NativeLNMPProfile) (NativeLNMPApprovalPlan, error) {
	host, err := ServiceHostIdentity()
	if err != nil {
		return NativeLNMPApprovalPlan{}, err
	}
	plan := NativeLNMPApprovalPlan{HostSHA256: host, CandidateSHA: p.Candidate.SHA256, Mode: "install",
		ConfigDiff: compareNativeLNMPConfiguration(candidate, previous), RequireReadinessEvidence: true,
		RequireWithdrawalEvidence: p.Current == nil}
	if p.Current != nil {
		plan.CurrentSHA, plan.CurrentVersion, plan.Mode = p.Current.SHA256, previous.Version, "restart"
		if p.ReloadNginx {
			plan.Mode = "reload"
		}
	}
	return plan, nil
}

func (a *NativeLNMPApproval) bind(baseline string) {
	a.BaselineSHA256 = baseline
	a.SHA256 = NativeLNMPApprovalFingerprint(a.Site, a.Version, a.Action, baseline, a.Manifest)
}

type nativeLNMPRuntimeBaseline struct {
	digest      string
	invocations string
}

func nativeLNMPBaseline(ctx context.Context, units *os.Root, candidate, previous nativeLNMPRelease) (nativeLNMPRuntimeBaseline, error) {
	var baseline nativeLNMPRuntimeBaseline
	if err := verifyLNMPUnitBaseline(units, candidate.units, previous.files); err != nil {
		return baseline, err
	}
	if previous.files != nil {
		invocations, err := previous.verifyActiveInvocations(ctx, units)
		if err != nil {
			return baseline, err
		}
		baseline.invocations = invocations
	} else if err := candidate.verifyWithdrawnUnits(ctx, units); err != nil {
		return baseline, err
	}
	digest, err := nativeLNMPBootBaseline(baseline.invocations)
	baseline.digest = digest
	return baseline, err
}

func nativeLNMPBootBaseline(invocations string) (string, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(strings.TrimSpace(string(boot))) != 36 {
		return "", errors.Join(errLNMPRelease, err)
	}
	values := []string{"native-lnmp-baseline-v1", strings.TrimSpace(string(boot))}
	if invocations != "" {
		values = append(values, invocations)
	}
	return sum([]byte(strings.Join(values, "\x00"))), nil
}

func (r nativeLNMPRelease) verifyInstalled(units *os.Root) (retErr error) {
	if err := verifyLNMPUnitBaseline(units, r.units, r.files); err != nil {
		return err
	}
	root, err := openLNMPConfigRoot(r.site.Config)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	for name, expected := range r.files {
		if slices.Contains(r.units, name) {
			continue
		}
		body, exists, err := readLNMPInstalledFile(root, name)
		if err != nil || !exists || body != expected {
			return errors.Join(errLNMPRelease, err)
		}
	}
	return nil
}

func (r nativeLNMPRelease) verifyActive(ctx context.Context, units *os.Root) error {
	_, err := r.verifyActiveInvocations(ctx, units)
	return err
}

func (r nativeLNMPRelease) verifyActiveInvocations(ctx context.Context, units *os.Root) (string, error) {
	if err := r.verifyInstalled(units); err != nil {
		return "", err
	}
	before, err := lnmpInvocations(ctx, r.units)
	if err != nil {
		return "", err
	}
	if r.site.NginxReload {
		if err := r.awaitNginxRevision(ctx); err != nil {
			return "", errors.Join(errLNMPRelease, err)
		}
	} else if !awaitProjectReadiness(ctx, nativeLNMPHealthURL(r.site.WebPort), 5*time.Second) {
		return "", errLNMPRelease
	}
	if err := verifyLNMPInvocations(ctx, r.units, before); err != nil {
		return "", err
	}
	return before, nil
}
