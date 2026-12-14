package localruntime

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestFirewallScanSourceTagsRotateByProjectDayAndKey(t *testing.T) {
	t.Parallel()
	key := bytes.Repeat([]byte{1}, 32)
	when := time.Date(2026, 12, 14, 18, 40, 0, 0, time.UTC)
	report := delivery.FirewallScanReport{Until: when, Signals: []delivery.FirewallScanSignal{{
		Source: netip.MustParseAddr("192.0.2.11"),
	}}}
	tag := func(key []byte, project string, report delivery.FirewallScanReport) string {
		t.Helper()
		tags, err := tagFirewallScanSources(key, project, report)
		if err != nil || len(tags) != 1 || !validFirewallScanTags(tags, true) {
			t.Fatalf("invalid source tags: %v", err)
		}
		return tags[0]
	}
	original := tag(key, "tenant\x00project", report)
	report.Scope = "other-zone"
	report.Until = when.In(time.FixedZone("east", 8*3600))
	report.Signals[0].Source = netip.MustParseAddr("::ffff:192.0.2.11")
	if got := tag(key, "tenant\x00project", report); got != original {
		t.Fatal("same source did not correlate across scopes")
	}
	if got := tag(key, "tenant\x00other", report); got == original {
		t.Fatal("different projects shared a source tag")
	}
	if got := tag(bytes.Repeat([]byte{2}, 32), "tenant\x00project", report); got == original {
		t.Fatal("rotating the secret did not change the tag")
	}
	report.Until = when.Add(24 * time.Hour)
	if got := tag(key, "tenant\x00project", report); got == original {
		t.Fatal("different UTC dates shared a tag")
	}
}
