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

type FirewallApprovalSummary struct {
	HostID          string         `json:"host_sha256"`
	CurrentRules    int            `json:"current_rules"`
	ProtectedTCP    []uint16       `json:"protected_tcp"`
	ProtectedUDP    []uint16       `json:"protected_udp,omitempty"`
	Block           []FirewallRule `json:"block,omitempty"`
	ScanScope       string         `json:"scan_scope,omitempty"`
	ScanPorts       []uint16       `json:"scan_ports,omitempty"`
	RollbackSeconds int            `json:"rollback_seconds"`
}

type firewallApproval struct {
	profile     FirewallApprovalProfile
	rules       FirewallProfile
	guard       FirewallGuard
	fingerprint string
}

func loadFirewallApproval(path string) (firewallApproval, error) {
	var item firewallApproval
	if err := DecodeFile(path, &item.profile); err != nil {
		return item, err
	}
	p := item.profile
	if !namePattern.MatchString(p.Name) || !versionPattern.MatchString(p.Version) || !validUnitPath(p.Executable) ||
		!hexDigestPattern.MatchString(p.ExecutableSHA) {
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
	intent, _, _, err := PreviewFirewallApproval(ctx, path)
	return intent, err
}

func FirewallApprovalGeneration(path string) (FirewallApprovalProfile, string, error) {
	p, err := loadFirewallApproval(path)
	if err != nil {
		return p.profile, "", err
	}
	generation, err := p.catalogGeneration()
	return p.profile, generation, err
}

func PreviewFirewallApproval(ctx context.Context, path string) (FirewallOperationIntent, string, FirewallApprovalSummary, error) {
	p, err := loadFirewallApproval(path)
	if err != nil {
		return FirewallOperationIntent{}, "", FirewallApprovalSummary{}, err
	}
	if err := checkProjectArtifact(ctx, p.profile.Executable, p.profile.ExecutableSHA, true); err != nil {
		return FirewallOperationIntent{}, "", FirewallApprovalSummary{}, err
	}
	preview, _, err := p.rules.previewFirewall(ctx)
	if err != nil {
		return FirewallOperationIntent{}, "", FirewallApprovalSummary{}, err
	}
	generation, err := p.catalogGeneration()
	if err != nil {
		return FirewallOperationIntent{}, "", FirewallApprovalSummary{}, err
	}
	summary := FirewallApprovalSummary{HostID: preview.HostID, CurrentRules: preview.CurrentRules,
		ProtectedTCP: p.rules.ProtectedTCP, ProtectedUDP: p.rules.ProtectedUDP, Block: preview.Block,
		ScanScope: preview.ScanScope, ScanPorts: preview.ScanPorts, RollbackSeconds: p.guard.RollbackSeconds}
	return p.intent(preview.PlanSHA256, preview.BaselineSHA256), generation, summary, nil
}

func (p firewallApproval) catalogGeneration() (string, error) {
	namespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil || !firewallNamespacePattern.MatchString(namespace) {
		return "", errors.Join(errFirewallChange, err)
	}
	return sum([]byte(p.fingerprint + "\x00" + namespace)), nil
}

func ExecuteFirewallOperation(ctx context.Context, path, id string, intent FirewallOperationIntent, execute bool,
	authorize func(context.Context) error,
) (string, bool, error) {
	p, err := loadFirewallApproval(path)
	if err != nil || !identifier(id) || p.intent(intent.RulesSHA256, intent.BaselineSHA256) != intent {
		return "", false, errors.Join(errFirewallChange, err)
	}
	state, err := p.observe(ctx, id, intent)
	if err != nil || state != "" || !execute {
		return state, false, err
	}
	if authorize == nil {
		return "", false, errFirewallChange
	}
	if err := checkProjectArtifact(ctx, p.profile.Executable, p.profile.ExecutableSHA, true); err != nil {
		return "", false, err
	}
	change, err := p.rules.applyGuardedFirewall(ctx, p.guard, intent.RulesSHA256, p.profile.Executable, firewallWriteApproval{id: id, authorize: authorize})
	if err != nil {
		return "", change.Attempt != "", err
	}
	return "guarded", true, nil
}

func (p firewallApproval) observe(ctx context.Context, id string, intent FirewallOperationIntent) (_ string, retErr error) {
	root, lock, err := lockDeliveryDirectory(ctx, p.guard.StateDir, errFirewallChange)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	record, err := readFirewallJournal(root)
	if errors.Is(err, os.ErrNotExist) || err == nil && record.OperationID != id {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	namespace, nsErr := os.Readlink("/proc/self/ns/net")
	if nsErr != nil || record.Namespace != namespace || record.HostID != p.rules.HostID ||
		record.PlanSHA256 != intent.RulesSHA256 || record.BaselineSHA256 != intent.BaselineSHA256 {
		return "", errors.Join(errFirewallChange, nsErr)
	}
	switch record.State {
	case "confirmed", "pending":
		if record.AppliedSHA256 == "" || record.State == "pending" && !time.Now().Before(record.Deadline) {
			return "", nil
		}
		current, err := p.rules.checkFirewallRevision(ctx, record.AppliedSHA256)
		if err != nil || current.owner != record.owner() {
			return "", errors.Join(errFirewallChange, err)
		}
		if record.State == "confirmed" {
			return "firewall_confirmed", nil
		}
		return "guarded", nil
	case "rolled_back":
		_, err := p.rules.checkFirewallRevision(ctx, record.BaselineSHA256)
		if err != nil {
			return "", err
		}
		return "firewall_reverted", nil
	}
	return "", nil
}
