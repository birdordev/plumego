package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	firewallTable = "plumego_panel"
	firewallOwner = "plumego-managed-v1"
	limitRuleset  = 1 << 20
)

type FirewallProfile struct {
	HostID       string         `json:"host_id"`
	NFT          string         `json:"nft"`
	ProtectedTCP []uint16       `json:"protected_tcp"`
	ProtectedUDP []uint16       `json:"protected_udp,omitempty"`
	Block        []FirewallRule `json:"block,omitempty"`
	ScanScope    string         `json:"scan_scope,omitempty"`
	ScanPorts    []uint16       `json:"scan_ports,omitempty"`
}

type FirewallRule struct {
	Source   netip.Prefix `json:"source"`
	Protocol string       `json:"protocol"`
	Port     uint16       `json:"port"`
}

type FirewallTable struct {
	Family string `json:"family"`
	Name   string `json:"name"`
	Owned  bool   `json:"owned"`
	Chains int    `json:"chains"`
	Rules  int    `json:"rules"`
}

type FirewallPreview struct {
	HostID         string         `json:"host_id"`
	ManagedTable   string         `json:"managed_table"`
	CurrentRules   int            `json:"current_rules"`
	BaselineSHA256 string         `json:"baseline_sha256"`
	PlanSHA256     string         `json:"plan_sha256"`
	Block          []FirewallRule `json:"block"`
	ScanScope      string         `json:"scan_scope,omitempty"`
	ScanPorts      []uint16       `json:"scan_ports,omitempty"`
}

type firewallState struct {
	tables   []FirewallTable
	baseline []json.RawMessage
	owner    string
}

var firewallAttemptPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)
var firewallNamespacePattern = regexp.MustCompile(`^net:\[[0-9]+\]$`)

func isFirewallOwner(comment string) bool {
	attempt, marked := strings.CutPrefix(comment, firewallOwner+":")
	return comment == firewallOwner || (marked && firewallAttemptPattern.MatchString(attempt))
}

func loadFirewall(path string) (FirewallProfile, error) {
	var profile FirewallProfile
	if err := DecodeFile(path, &profile); err != nil {
		return profile, err
	}
	host, err := ServiceHostIdentity()
	if err != nil || !safeAbsolute(profile.NFT) || profile.HostID != host {
		return profile, errors.New("firewall profile does not match local host")
	}
	return profile, nil
}

func (p FirewallProfile) nft(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.NFT, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd
}

func ReadFirewallInventory(ctx context.Context, profilePath string) ([]FirewallTable, error) {
	profile, err := loadFirewall(profilePath)
	if err != nil {
		return nil, err
	}
	state, err := profile.readFirewall(ctx)
	return state.tables, err
}

func (p FirewallProfile) readFirewall(ctx context.Context) (firewallState, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := p.nft(ctx, "--json", "--stateless", "list", "ruleset")
	reader, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return firewallState{}, errors.New("cannot read nftables rules")
	}
	raw, readErr := io.ReadAll(io.LimitReader(reader, limitRuleset+1))
	if readErr != nil || len(raw) > limitRuleset {
		cancel()
	}
	if err := cmd.Wait(); err != nil || readErr != nil || len(raw) > limitRuleset {
		return firewallState{}, errors.New("unable to read bounded nftables inventory")
	}
	return parseFirewallState(raw)
}

func parseFirewallState(raw []byte) (firewallState, error) {
	var doc struct {
		Entries []map[string]json.RawMessage `json:"nftables"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Entries == nil {
		return firewallState{}, errors.New("invalid nftables inventory")
	}
	state := firewallState{tables: []FirewallTable{}}
	type tableKey struct{ family, name string }
	positions := make(map[tableKey]int)
	for _, entry := range doc.Entries {
		if len(entry) != 1 {
			return firewallState{}, errors.New("invalid nftables object")
		}
		for kind, item := range entry {
			if kind == "metainfo" {
				continue
			}
			var header struct{ Family, Name, Table, Comment string }
			if json.Unmarshal(item, &header) != nil {
				return firewallState{}, errors.New("invalid nftables object")
			}
			name := header.Table
			if kind == "table" {
				name = header.Name
			}
			key := tableKey{header.Family, name}
			if kind == "table" {
				managed := key.family == "inet" && key.name == firewallTable
				positions[key] = len(state.tables)
				state.tables = append(state.tables, FirewallTable{Family: key.family, Name: key.name,
					Owned: managed && isFirewallOwner(header.Comment)})
				if managed {
					state.owner = header.Comment
				}
			} else if position, ok := positions[key]; ok {
				switch kind {
				case "chain":
					state.tables[position].Chains++
				case "rule":
					state.tables[position].Rules++
				}
			}
			if key.family == "inet" && key.name == firewallTable {
				item, err := stableFirewallObject(kind, item)
				if err != nil {
					return firewallState{}, err
				}
				state.baseline = append(state.baseline, item)
			}
		}
	}
	return state, nil
}

func stableFirewallObject(kind string, raw json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	delete(fields, "handle")
	return json.Marshal(map[string]any{kind: fields})
}

func PreviewFirewall(ctx context.Context, profilePath string) (FirewallPreview, error) {
	profile, err := loadFirewall(profilePath)
	if err != nil {
		return FirewallPreview{}, err
	}
	preview, _, err := profile.previewFirewall(ctx)
	return preview, err
}

func (profile FirewallProfile) previewFirewall(ctx context.Context) (FirewallPreview, string, error) {
	candidate, err := profile.firewallCandidate()
	if err != nil {
		return FirewallPreview{}, "", err
	}
	state, err := profile.readFirewall(ctx)
	if err != nil {
		return FirewallPreview{}, "", err
	}
	currentRules := 0
	for _, table := range state.tables {
		if table.Family == "inet" && table.Name == firewallTable {
			if !table.Owned {
				return FirewallPreview{}, "", errors.New("managed firewall table name is already in use")
			}
			currentRules = table.Rules
		}
	}
	if err := profile.firewallTransaction(ctx, candidate, true); err != nil {
		return FirewallPreview{}, "", err
	}
	baseline, err := state.fingerprint()
	if err != nil {
		return FirewallPreview{}, "", err
	}
	return FirewallPreview{HostID: profile.HostID, ManagedTable: firewallTable, CurrentRules: currentRules,
		BaselineSHA256: baseline, PlanSHA256: sum([]byte(profile.HostID + "\x00" + baseline + "\x00" + candidate)),
		Block: profile.Block, ScanScope: profile.ScanScope, ScanPorts: profile.ScanPorts}, candidate, nil
}

func (state firewallState) fingerprint() (string, error) {
	raw, err := json.Marshal(state.baseline)
	if err != nil {
		return "", err
	}
	return sum(raw), nil
}

func (p FirewallProfile) firewallTransaction(ctx context.Context, batch string, dry bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"--file", "-"}
	if dry {
		args = append([]string{"--check"}, args...)
	}
	cmd := p.nft(ctx, args...)
	cmd.Stdin = bytes.NewBufferString(batch)
	if err := cmd.Run(); err != nil {
		return errors.New("nftables rejected the managed rules transaction")
	}
	return nil
}

func (p FirewallProfile) firewallCandidate() (string, error) {
	if len(p.ProtectedTCP) == 0 || len(p.ProtectedTCP)+len(p.ProtectedUDP) > 64 ||
		slices.Contains(p.ProtectedTCP, 0) || slices.Contains(p.ProtectedUDP, 0) || len(p.Block) > 128 {
		return "", errors.New("declare the management ports before preview")
	}
	var lines []string
	seen := make(map[FirewallRule]struct{}, len(p.Block))
	for _, rule := range p.Block {
		if !rule.Source.IsValid() || rule.Source != rule.Source.Masked() || rule.Source.Addr().Is4In6() ||
			(rule.Protocol != "tcp" && rule.Protocol != "udp") || rule.Port == 0 {
			return "", errors.New("invalid firewall block rule")
		}
		if (rule.Protocol == "tcp" && slices.Contains(p.ProtectedTCP, rule.Port)) ||
			(rule.Protocol == "udp" && slices.Contains(p.ProtectedUDP, rule.Port)) {
			return "", errors.New("firewall candidate targets a protected management port")
		}
		if _, duplicate := seen[rule]; duplicate {
			return "", errors.New("duplicate firewall block rule")
		}
		seen[rule] = struct{}{}
		family := "ip6"
		if rule.Source.Addr().Is4() {
			family = "ip"
		}
		lines = append(lines, fmt.Sprintf("add rule inet %s inbound %s saddr %s %s dport %d counter drop\n",
			firewallTable, family, rule.Source, rule.Protocol, rule.Port))
	}
	slices.Sort(lines)
	header := fmt.Sprintf("destroy table inet %[1]s\nadd table inet %[1]s { comment \"%[2]s\"; }\n"+
		"add chain inet %[1]s inbound { type filter hook input priority 20; policy accept; }\n"+
		"add rule inet %[1]s inbound iifname \"lo\" accept\n", firewallTable, firewallOwner)
	observation, err := p.firewallScanRule()
	if err != nil {
		return "", err
	}
	return header + observation + strings.Join(lines, ""), nil
}
