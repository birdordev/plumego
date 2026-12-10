package delivery

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFirewallScanUsesDistinctTargetsAndTrustedRecords(t *testing.T) {
	profile := FirewallScanProfile{Scope: "site", MinTargets: 3, Ignore: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}}
	until := time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC)
	from := until.Add(-time.Minute)
	var logs bytes.Buffer
	write := func(message, transport string, at time.Time) {
		t.Helper()
		if err := json.NewEncoder(&logs).Encode(firewallScanJournalEntry{
			Message: message, Transport: transport, Timestamp: strconv.FormatInt(at.UnixMicro(), 10),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range []string{
		"SRC=192.0.2.1 DST=203.0.113.1 PROTO=TCP DPT=22",
		"SRC=192.0.2.1 DST=203.0.113.1 PROTO=TCP DPT=22",
		"SRC=192.0.2.1 DST=203.0.113.1 PROTO=TCP DPT=443",
		"SRC=192.0.2.1 DST=203.0.113.2 PROTO=TCP DPT=443",
		"SRC=198.51.100.2 DST=203.0.113.2 PROTO=TCP DPT=443",
		"SRC=192.0.2.1 DST=203.0.113.2 PROTO=TCP DPT=443 DPT=444",
		"SRC=2001:db8::1 DST=2001:db8::10 PROTO=TCP DPT=443",
	} {
		write("plumego-scan site "+entry, "kernel", until)
	}
	write("plumego-scan site SRC=192.0.2.1 DST=203.0.113.3 PROTO=TCP DPT=22", "syslog", until)
	write("plumego-scan rogue SRC=192.0.2.1 DST=203.0.113.3 PROTO=TCP DPT=22", "kernel", until)
	write("plumego-scan site SRC=192.0.2.1 DST=203.0.113.3 PROTO=TCP DPT=22", "kernel", from.Add(-time.Second))
	report, err := profile.summarizeFirewallScan(&logs, from, until)
	if err != nil || report.Samples != 5 || report.Malformed != 3 || report.Truncated || len(report.Signals) != 1 {
		t.Fatalf("incorrect scan summary: %+v %v", report, err)
	}
	signal := report.Signals[0]
	if signal.Source != netip.MustParseAddr("192.0.2.1") || signal.Targets != 3 || signal.Packets != 4 || !signal.ObservedAt.Equal(until) {
		t.Fatalf("incorrect distinct target count: %+v", signal)
	}
}

func TestFirewallScanReportsTruncatedJournal(t *testing.T) {
	profile := FirewallScanProfile{Scope: "site", MinTargets: 3}
	report, err := profile.summarizeFirewallScan(strings.NewReader(strings.Repeat("{}\n", firewallScanRecords+1)), time.Time{}, time.Now())
	if err != nil || !report.Truncated || report.Malformed != firewallScanRecords {
		t.Fatalf("expected truncation: %+v %v", report, err)
	}
	_, err = profile.summarizeFirewallScan(strings.NewReader(strings.Repeat("{}\n", firewallScanRecords+2)), time.Time{}, time.Now())
	if err == nil {
		t.Fatal("unbounded journal was accepted")
	}
}
