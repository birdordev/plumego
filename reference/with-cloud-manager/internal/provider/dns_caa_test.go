package provider

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeDNSCAAValues(t *testing.T) {
	for _, entry := range []struct{ input, expected string }{
		{`128 ISSUEWILD "Ca.example.NET.; Account=AbC; method=dns-01"`, `128 issuewild "ca.example.net; Account=AbC; method=dns-01"`},
		{`0 issue CA.EXAMPLE.NET.`, `0 issue "ca.example.net"`},
		{`0 issue ";"`, `0 issue ";"`},
		{`0 issue ""`, `0 issue ";"`},
		{`0 iodef mailto:Ops@example.net`, `0 iodef "mailto:Ops@example.net"`},
		{`0 iodef "https://report.example.net/Caa"`, `0 iodef "https://report.example.net/Caa"`},
	} {
		values, ok := NormalizeDNSCAAValues([]string{entry.input})
		if !ok || !slices.Equal(values, []string{entry.expected}) {
			t.Errorf("%q: values=%q accepted=%t", entry.input, values, ok)
		}
	}
	for _, input := range []string{
		`1 issue "ca.example.net"`, `128 unknown "anything"`, `0 issue "ca.example.net`,
		`0 issue "ca.example.net" "extra"`, `0 issue "ca.example.net; bad"`, `0 issue "ca.example.net; a=b; A=c"`,
		`0 issue "ca.example.net; a=b c"`, `0 issue "ca.example.net; a=\1"`, `0 issue "ca.example.net; a=[x]"`, `0 issue "192.0.2.1"`,
		`0 issue "_; x=y"`, `0 issue "; x=y"`, `0 iodef mailto:invalid`, `0 iodef ftp://report.example.net`,
		`0 iodef https://user:pass@report.example.net`, `0 iodef https://report.example.net/?token=value`,
		"0 issue\nca.example.net", "0 issue ca.example.中文", `0 iodef "https://report.example.net/` + strings.Repeat("a", 256) + `"`,
	} {
		if _, ok := NormalizeDNSCAAValues([]string{input}); ok {
			t.Errorf("accepted unsupported CAA value %q", input)
		}
	}
	if _, ok := NormalizeDNSCAAValues([]string{`0 issue CA.EXAMPLE.NET.`, `0 issue "ca.example.net"`}); ok {
		t.Fatal("accepted duplicate values after canonicalization")
	}
}

func TestDNSCAAProjectionAndTopology(t *testing.T) {
	zone := DNSZoneRef{ID: "zone", Name: "example.test"}
	spec := DNSRecordSpec{Name: "a.sub.example.test", Type: DNSCAARecordType, Value: `0 issue "ca.example.net"`, TTL: 600}
	for _, vendor := range []string{TencentCVM, AlibabaECS, HuaweiECS} {
		t.Run(vendor, func(t *testing.T) {
			if !spec.ValidFor(vendor) || !spec.InZone(zone) {
				t.Fatal("canonical CAA specification rejected")
			}
			original := spec.DefaultLineRecord(vendor)
			original.ID, original.Status = "record", "disable"
			if !spec.Matches(original) || !spec.ConflictsWith(zone, vendor, original) ||
				!(DNSRecordDeletion{Zone: zone, Record: original}).ValidFor(vendor) ||
				!(DNSRecordStatusChange{Zone: zone, Record: original, Enabled: true}).ValidFor(vendor) {
				t.Fatal("managed record was not accepted for the expected lifecycle operations")
			}
			other := original
			other.ID = "other"
			if err := other.SetValues([]string{`0 issuewild Other.EXAMPLE.net.`}, nil); err != nil {
				t.Fatal(err)
			}
			if spec.ConflictsWith(zone, vendor, other) != (vendor == HuaweiECS) ||
				original.ConflictsWithTopology(zone, vendor, []DNSRecord{original}) {
				t.Fatal("incorrect record-set cohabitation or self-conflict")
			}
			if err := other.SetValues([]string{other.Values[0], `128 future "unmanaged"`}, nil); err != nil ||
				NormalizeDNSRecords(zone, []DNSRecord{other}) != nil || other.ValueCount != 2 || len(other.Values) != 0 ||
				!spec.ConflictsWith(zone, vendor, other) || (DNSRecordDeletion{Zone: zone, Record: other}).ValidFor(vendor) {
				t.Fatal("partial projection allowed an ambiguous write or rejected a zone snapshot")
			}
			for _, obstacle := range []DNSRecord{
				{ID: "alias", Name: spec.Name, Type: "CNAME", Values: []string{"edge.example.net"}},
				{ID: "delegation", Name: "sub.example.test", Type: "NS"},
				{ID: "redirect", Name: "sub.example.test", Type: "DNAME"},
			} {
				if !spec.ConflictsWith(zone, vendor, obstacle) || !original.ConflictsWithTopology(zone, vendor, []DNSRecord{obstacle}) {
					t.Errorf("missed topology conflict with %s", obstacle.Type)
				}
			}
		})
	}
}
