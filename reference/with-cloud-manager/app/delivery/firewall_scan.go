package delivery

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const firewallScanPrefix = "plumego-scan "
const firewallScanRecords = 2048

var firewallScanScope = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
var errFirewallScan = errors.New("site firewall scan evidence could not be read")

type FirewallScanProfile struct {
	HostID        string         `json:"host_id"`
	Scope         string         `json:"scope"`
	Journalctl    string         `json:"journalctl"`
	WindowSeconds int            `json:"window_seconds"`
	MinTargets    int            `json:"min_targets"`
	Ignore        []netip.Prefix `json:"ignore_sources,omitempty"`
}

type FirewallScanSignal struct {
	Source     netip.Addr `json:"source"`
	Targets    int        `json:"distinct_targets"`
	Packets    int        `json:"packets"`
	ObservedAt time.Time  `json:"last_seen_at"`
}

type FirewallScanReport struct {
	Scope     string               `json:"scope"`
	From      time.Time            `json:"from"`
	Until     time.Time            `json:"until"`
	Samples   int                  `json:"samples"`
	Malformed int                  `json:"malformed"`
	Truncated bool                 `json:"truncated"`
	Signals   []FirewallScanSignal `json:"signals"`
}

type firewallScanDiagnostics struct{ seen bool }

func (d *firewallScanDiagnostics) Write(data []byte) (int, error) {
	d.seen = d.seen || len(data) > 0
	return len(data), nil
}

func (p FirewallProfile) firewallScanRule() (string, error) {
	if len(p.ScanPorts) == 0 && p.ScanScope == "" {
		return "", nil
	}
	if !firewallScanScope.MatchString(p.ScanScope) || len(p.ScanPorts) < 3 || len(p.ScanPorts) > 64 {
		return "", errFirewallScan
	}
	sorted := slices.Clone(p.ScanPorts)
	slices.Sort(sorted)
	if sorted[0] == 0 || len(slices.Compact(slices.Clone(sorted))) != len(sorted) {
		return "", errFirewallScan
	}
	ports := make([]string, len(sorted))
	for i, port := range sorted {
		ports[i] = strconv.Itoa(int(port))
	}
	return fmt.Sprintf("add rule inet %s inbound ct state new tcp flags & (syn | ack) == syn tcp dport { %s } limit rate 20/second burst 40 packets log prefix %q\n",
		firewallTable, strings.Join(ports, ", "), firewallScanPrefix+p.ScanScope+" "), nil
}

func (p FirewallScanProfile) valid(host string) bool {
	if p.HostID != host || !firewallScanScope.MatchString(p.Scope) || !safeAbsolute(p.Journalctl) ||
		p.WindowSeconds < 30 || p.WindowSeconds > 3600 || p.MinTargets < 3 || p.MinTargets > 64 || len(p.Ignore) > 64 {
		return false
	}
	for _, prefix := range p.Ignore {
		if !prefix.IsValid() || prefix != prefix.Masked() || prefix.Addr().Is4In6() {
			return false
		}
	}
	return true
}

func ReadFirewallScan(ctx context.Context, profilePath string) (FirewallScanReport, error) {
	var profile FirewallScanProfile
	if err := DecodeFile(profilePath, &profile); err != nil {
		return FirewallScanReport{}, err
	}
	host, err := ServiceHostIdentity()
	if err != nil || !profile.valid(host) {
		return FirewallScanReport{}, errFirewallScan
	}
	return profile.readFirewallScan(ctx, time.Now().UTC().Truncate(time.Second))
}

func (p FirewallScanProfile) readFirewallScan(ctx context.Context, until time.Time) (FirewallScanReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	from := until.Add(-time.Duration(p.WindowSeconds) * time.Second)
	command := exec.CommandContext(ctx, p.Journalctl, "--no-pager", "--quiet", "--boot=0", "--output=json",
		"--output-fields=MESSAGE,_TRANSPORT", "--lines="+strconv.Itoa(firewallScanRecords+1),
		"--since=@"+strconv.FormatInt(from.Unix(), 10), "--until=@"+strconv.FormatInt(until.Unix(), 10),
		"--grep=^"+firewallScanPrefix+p.Scope+" ", "_TRANSPORT=kernel")
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	var diagnostics firewallScanDiagnostics
	command.Stderr = &diagnostics
	output, err := command.StdoutPipe()
	if err != nil || command.Start() != nil {
		return FirewallScanReport{}, errFirewallScan
	}
	report, readErr := p.summarizeFirewallScan(output, from, until)
	if readErr != nil {
		cancel()
	}
	err = command.Wait()
	var exit *exec.ExitError
	noMatches := errors.As(err, &exit) && exit.ExitCode() == 1 && !diagnostics.seen && report.Samples == 0 &&
		report.Malformed == 0 && !report.Truncated
	if readErr != nil || (err != nil && !noMatches) || ctx.Err() != nil {
		return FirewallScanReport{}, errFirewallScan
	}
	return report, nil
}

type firewallScanJournalEntry struct {
	Timestamp string `json:"__REALTIME_TIMESTAMP"`
	Transport string `json:"_TRANSPORT"`
	Message   string `json:"MESSAGE"`
}

type firewallScanGroup struct {
	targets map[netip.AddrPort]bool
	signal  FirewallScanSignal
}

func (p FirewallScanProfile) summarizeFirewallScan(source io.Reader, from, until time.Time) (FirewallScanReport, error) {
	report := FirewallScanReport{Scope: p.Scope, From: from, Until: until, Signals: []FirewallScanSignal{}}
	groups := make(map[netip.Addr]*firewallScanGroup)
	reader := bufio.NewScanner(source)
	reader.Buffer(make([]byte, 4096), 16<<10)
	prefix := firewallScanPrefix + p.Scope + " "
	skipped := 0
	for reader.Scan() {
		if report.Samples+report.Malformed+skipped == firewallScanRecords {
			report.Truncated = true
			if reader.Scan() {
				return FirewallScanReport{}, errFirewallScan
			}
			break
		}
		var entry firewallScanJournalEntry
		if json.Unmarshal(reader.Bytes(), &entry) != nil || entry.Transport != "kernel" {
			report.Malformed++
			continue
		}
		micros, err := strconv.ParseInt(entry.Timestamp, 10, 64)
		message, marked := strings.CutPrefix(entry.Message, prefix)
		seen := time.UnixMicro(micros).UTC()
		src, address, valid := firewallScanEndpoint(message)
		if err != nil || !marked || !valid {
			report.Malformed++
			continue
		}
		if seen.Before(from) || seen.After(until) || slices.ContainsFunc(p.Ignore, func(block netip.Prefix) bool { return block.Contains(src) }) {
			skipped++
			continue
		}
		report.Samples++
		group := groups[src]
		if group == nil {
			group = &firewallScanGroup{targets: make(map[netip.AddrPort]bool), signal: FirewallScanSignal{Source: src}}
			groups[src] = group
		}
		group.targets[address] = true
		group.signal.Packets++
		if seen.After(group.signal.ObservedAt) {
			group.signal.ObservedAt = seen
		}
	}
	for _, group := range groups {
		group.signal.Targets = len(group.targets)
		if group.signal.Targets >= p.MinTargets {
			report.Signals = append(report.Signals, group.signal)
		}
	}
	slices.SortFunc(report.Signals, func(a, b FirewallScanSignal) int {
		if a.Targets != b.Targets {
			return b.Targets - a.Targets
		}
		return a.Source.Compare(b.Source)
	})
	return report, reader.Err()
}

func firewallScanEndpoint(message string) (netip.Addr, netip.AddrPort, bool) {
	fields := make(map[string]string, 4)
	for _, field := range strings.Fields(message) {
		key, value, present := strings.Cut(field, "=")
		if present && (key == "SRC" || key == "DST" || key == "PROTO" || key == "DPT") {
			if _, duplicate := fields[key]; duplicate {
				return netip.Addr{}, netip.AddrPort{}, false
			}
			fields[key] = value
		}
	}
	src, srcErr := netip.ParseAddr(fields["SRC"])
	dst, dstErr := netip.ParseAddr(fields["DST"])
	port, portErr := strconv.ParseUint(fields["DPT"], 10, 16)
	valid := srcErr == nil && dstErr == nil && portErr == nil && port != 0 && fields["PROTO"] == "TCP" &&
		src.Zone() == "" && dst.Zone() == "" && !src.IsUnspecified() && !src.IsMulticast() && !dst.IsUnspecified()
	return src.Unmap(), netip.AddrPortFrom(dst.Unmap(), uint16(port)), valid
}
