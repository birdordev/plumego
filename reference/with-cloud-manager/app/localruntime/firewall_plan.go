package localruntime

import (
	"encoding/json"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

type firewallManifest struct {
	Target    firewallTarget                   `json:"target"`
	IntentSHA string                           `json:"intent_sha256"`
	Summary   delivery.FirewallApprovalSummary `json:"summary"`
}

func (p OperationPlan) firewallBound() bool { return p.Kind == firewallChangeKind && p.Manifest != "" }

func (p OperationPlan) firewallManifest() (firewallManifest, bool) {
	var m firewallManifest
	if !p.firewallBound() || len(p.Manifest) > 16<<10 || json.Unmarshal([]byte(p.Manifest), &m) != nil ||
		!m.Target.valid() || m.Target.Name != p.Target || m.Target.Version != p.Version || p.Action != "apply" ||
		!validSHA(p.ArtifactSHA256) || !validSHA(p.BaselineSHA256) || !validSHA(m.IntentSHA) ||
		!validFirewallSummary(m.Summary) || p.SHA256 != p.firewallFingerprint() {
		return m, false
	}
	canonical, err := json.Marshal(m)
	return m, err == nil && string(canonical) == p.Manifest
}

func (p OperationPlan) firewallFingerprint() string {
	return digest([]byte(strings.Join([]string{"firewall-console-v1", p.Target, p.Version, p.Action,
		p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}

func validFirewallSummary(s delivery.FirewallApprovalSummary) bool {
	if !validSHA(s.HostID) || s.CurrentRules < 0 || s.CurrentRules > 1<<20 || s.RollbackSeconds < 30 || s.RollbackSeconds > 300 ||
		len(s.ProtectedTCP) == 0 || len(s.ProtectedTCP)+len(s.ProtectedUDP) > 64 || len(s.Block) > 128 ||
		slices.Contains(s.ProtectedTCP, 0) || slices.Contains(s.ProtectedUDP, 0) || slices.Contains(s.ScanPorts, 0) ||
		(s.ScanScope == "") != (len(s.ScanPorts) == 0) || s.ScanScope != "" && (!validLabel.MatchString(s.ScanScope) || len(s.ScanPorts) < 3 || len(s.ScanPorts) > 64) {
		return false
	}
	seen := make(map[delivery.FirewallRule]struct{}, len(s.Block))
	for _, rule := range s.Block {
		if !rule.Source.IsValid() || rule.Source != rule.Source.Masked() || rule.Source.Addr().Is4In6() || rule.Port == 0 ||
			rule.Protocol != "tcp" && rule.Protocol != "udp" || rule.Protocol == "tcp" && slices.Contains(s.ProtectedTCP, rule.Port) ||
			rule.Protocol == "udp" && slices.Contains(s.ProtectedUDP, rule.Port) {
			return false
		}
		if _, duplicate := seen[rule]; duplicate {
			return false
		}
		seen[rule] = struct{}{}
	}
	return true
}
