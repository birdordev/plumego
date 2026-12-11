package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

type FirewallApprovalProfile struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Rules         string `json:"rules"`
	Guard         string `json:"guard"`
	Executable    string `json:"rollback_executable"`
	ExecutableSHA string `json:"rollback_executable_sha256"`
}

type FirewallOperationIntent struct {
	Name, Version, SHA256, RulesSHA256, BaselineSHA256 string
}

type firewallApproval struct {
	profile     FirewallApprovalProfile
	rules       FirewallProfile
	guard       FirewallGuard
	fingerprint string
}

func loadFirewallApproval(ctx context.Context, path string) (firewallApproval, error) {
	var item firewallApproval
	if err := DecodeFile(path, &item.profile); err != nil {
		return item, err
	}
	p := item.profile
	if !namePattern.MatchString(p.Name) || !versionPattern.MatchString(p.Version) || !validUnitPath(p.Executable) ||
		!hexDigestPattern.MatchString(p.ExecutableSHA) || checkProjectArtifact(ctx, p.Executable, p.ExecutableSHA, true) != nil {
		return item, errFirewallChange
	}
	if err := DecodeFile(p.Guard, &item.guard); err != nil {
		return item, err
	}
	guard := item.guard
	if !validUnitPath(guard.SystemdRun) || privateDirectory(guard.StateDir) != nil || guard.RollbackSeconds < 30 || guard.RollbackSeconds > 300 ||
		checkFirewallNamespace(guard.Namespace) != nil {
		return item, errFirewallChange
	}
	rules, err := loadFirewall(p.Rules)
	if err != nil {
		return item, err
	}
	item.rules = rules
	data, err := json.Marshal(struct {
		Profile FirewallApprovalProfile
		Rules   FirewallProfile
		Guard   FirewallGuard
	}{p, rules, guard})
	if err != nil {
		return item, err
	}
	item.fingerprint = sum(data)
	return item, nil
}

func (p firewallApproval) intent(plan, baseline string) FirewallOperationIntent {
	return FirewallOperationIntent{Name: p.profile.Name, Version: p.profile.Version, RulesSHA256: plan, BaselineSHA256: baseline,
		SHA256: sum([]byte("plumego-approved-firewall-v1\x00" + p.fingerprint + "\x00" + plan + "\x00" + baseline))}
}

func PlanFirewallOperation(ctx context.Context, path string) (FirewallOperationIntent, error) {
	p, err := loadFirewallApproval(ctx, path)
	if err != nil {
		return FirewallOperationIntent{}, err
	}
	preview, _, err := p.rules.previewFirewall(ctx)
	if err != nil {
		return FirewallOperationIntent{}, err
	}
	return p.intent(preview.PlanSHA256, preview.BaselineSHA256), nil
}

func ExecuteFirewallOperation(ctx context.Context, path, id string, intent FirewallOperationIntent, execute bool,
	authorize func(context.Context) error,
) (string, bool) {
	p, err := loadFirewallApproval(ctx, path)
	if err != nil || !identifier(id) || p.intent(intent.RulesSHA256, intent.BaselineSHA256) != intent {
		return "", false
	}
	if state := p.observe(ctx, id, intent); state != "" || !execute || authorize == nil {
		return state, false
	}
	change, err := p.rules.applyGuardedFirewall(ctx, p.guard, intent.RulesSHA256, p.profile.Executable, firewallWriteApproval{id: id, authorize: authorize})
	if err != nil {
		return "", change.Attempt != ""
	}
	return "guarded", true
}

func (p firewallApproval) observe(ctx context.Context, id string, intent FirewallOperationIntent) string {
	root, lock, err := lockDeliveryDirectory(ctx, p.guard.StateDir, errFirewallChange)
	if err != nil {
		return ""
	}
	defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	record, err := readFirewallJournal(root)
	namespace, nsErr := os.Readlink("/proc/self/ns/net")
	if err != nil || nsErr != nil || record.Namespace != namespace || record.HostID != p.rules.HostID ||
		record.OperationID != id || record.PlanSHA256 != intent.RulesSHA256 || record.BaselineSHA256 != intent.BaselineSHA256 {
		return ""
	}
	switch record.State {
	case "confirmed", "pending":
		if record.AppliedSHA256 == "" || record.State == "pending" && !time.Now().Before(record.Deadline) {
			return ""
		}
		if current, err := p.rules.checkFirewallRevision(ctx, record.AppliedSHA256); err == nil && current.owner == record.owner() {
			return "guarded"
		}
	case "rolled_back":
		if _, err := p.rules.checkFirewallRevision(ctx, record.BaselineSHA256); err == nil {
			return "firewall_reverted"
		}
	}
	return ""
}
