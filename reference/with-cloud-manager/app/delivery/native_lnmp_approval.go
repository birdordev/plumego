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
	HostSHA256        string               `json:"host_sha256"`
	CandidateSHA      string               `json:"candidate_sha256"`
	CurrentSHA        string               `json:"current_sha256,omitempty"`
	CurrentVersion    string               `json:"current_version,omitempty"`
	Mode              string               `json:"mode"`
	CatalogGeneration string               `json:"catalog_generation,omitempty"`
	ConfigDiff        NativeLNMPConfigDiff `json:"config_diff,omitzero"`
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

func PlanNativeLNMPApproval(ctx context.Context, path, action string) (NativeLNMPApproval, error) {
	approval, _, _, err := runNativeLNMPApproval(ctx, path, action, "", nil, true, false, nil)
	return approval, err
}

func ExecuteNativeLNMPApproval(ctx context.Context, path string, approval NativeLNMPApproval, execute bool,
	authorize func(context.Context) error,
) (string, bool, error) {
	manifest, err := ParseNativeLNMPApproval(approval.Manifest, approval.Version, approval.Action)
	if err != nil {
		return "", false, err
	}
	_, state, wrote, err := runNativeLNMPApproval(ctx, path, approval.Action, manifest.CatalogGeneration,
		&approval, manifest.ConfigDiff != (NativeLNMPConfigDiff{}), execute, authorize)
	return state, wrote, err
}

func runNativeLNMPApproval(ctx context.Context, path, action, catalogGeneration string, approved *NativeLNMPApproval, includeDiff, execute bool,
	authorize func(context.Context) error,
) (_ NativeLNMPApproval, _ string, _ bool, retErr error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return NativeLNMPApproval{}, "", false, errLNMPRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var profile NativeLNMPReleaseProfile
	if err := DecodeFile(path, &profile); err != nil {
		return NativeLNMPApproval{}, "", false, err
	}
	candidate, previous, err := profile.load(ctx)
	if err != nil {
		return NativeLNMPApproval{}, "", false, err
	}
	intent, err := profile.approval(candidate, previous, action, catalogGeneration, includeDiff)
	if err != nil {
		return intent, "", false, err
	}
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return intent, "", false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	if approved != nil {
		intent.bind(approved.BaselineSHA256)
		if intent != *approved {
			return intent, "", false, errLNMPRelease
		}
		if !execute {
			if err := candidate.verifyActive(ctx, units); err != nil {
				return intent, "", false, err
			}
			return intent, "active", false, nil
		}
	}
	baseline, err := nativeLNMPBaseline(ctx, units, candidate, previous)
	if err != nil {
		return intent, "", false, err
	}
	intent.bind(baseline.digest)
	if approved == nil {
		if _, err := profile.apply(ctx, units, candidate, previous, baseline.invocations, false); err != nil {
			return intent, "", false, err
		}
		return intent, "planned", false, nil
	}
	if intent != *approved || authorize == nil {
		return intent, "", false, errLNMPRelease
	}
	if _, err := profile.apply(ctx, units, candidate, previous, baseline.invocations, false); err != nil {
		return intent, "", false, err
	}
	if err := authorize(ctx); err != nil {
		return intent, "", false, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	latest, err := nativeLNMPBaseline(ctx, units, candidate, previous)
	if err != nil || latest != baseline {
		return intent, "", false, &OperationPhaseError{Phase: "preflight", Err: errors.Join(errLNMPRelease, err)}
	}
	state, err := profile.apply(ctx, units, candidate, previous, baseline.invocations, true)
	if state == "active" {
		if verifyErr := candidate.verifyActive(ctx, units); verifyErr != nil {
			return intent, "", true, errors.Join(err, verifyErr)
		}
	}
	return intent, state, true, err
}

func (p NativeLNMPReleaseProfile) approval(candidate, previous nativeLNMPRelease, action, generation string, includeDiff bool) (NativeLNMPApproval, error) {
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
	if !includeDiff {
		plan.ConfigDiff = NativeLNMPConfigDiff{}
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
		ConfigDiff: compareNativeLNMPConfiguration(candidate, previous)}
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
