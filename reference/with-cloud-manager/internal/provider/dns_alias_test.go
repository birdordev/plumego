package provider

import "testing"

func TestDNSAliasTopologyCycles(t *testing.T) {
	zone := DNSZoneRef{ID: "zone-example", Name: "example.test"}
	alias := func(owner, target, line string) DNSRecord {
		return DNSRecord{ID: owner + ":" + line, Name: owner, Type: "CNAME", Line: line, Values: []string{target}, Status: "enable"}
	}
	candidate := alias("a.example.test", "b.example.test", "0")
	disabled := alias("b.example.test", "a.example.test", "0")
	disabled.Status = "disable"
	for _, tc := range []struct {
		name      string
		candidate DNSRecord
		records   []DNSRecord
		want      bool
	}{
		{"indirect", candidate, []DNSRecord{alias("b.example.test", "c.example.test", "0"), alias("c.example.test", "a.example.test", "0")}, true},
		{"disabled link", candidate, []DNSRecord{disabled}, false},
		{"unreachable loop", candidate, []DNSRecord{alias("c.example.test", "d.example.test", "0"), alias("d.example.test", "c.example.test", "0")}, false},
		{"external target", alias("a.example.test", "a.other.test", "0"), []DNSRecord{alias("a.other.test", "a.example.test", "0")}, false},
		{"overridden default", candidate, []DNSRecord{alias("b.example.test", "a.example.test", "line-a"), alias("a.example.test", "outside.test", "line-a")}, false},
		{"default fallback", candidate, []DNSRecord{alias("b.example.test", "a.example.test", "line-a")}, true},
		{"separate lines", alias("a.example.test", "b.example.test", "line-a"), []DNSRecord{alias("b.example.test", "a.example.test", "line-b")}, false},
		{"replaced alias", candidate, []DNSRecord{alias("a.example.test", "c.example.test", "0"), alias("c.example.test", "a.example.test", "0")}, false},
		{"wildcard self", alias("*.example.test", "b.example.test", "0"), nil, true},
		{"wildcard exact override", alias("*.example.test", "b.example.test", "0"), []DNSRecord{{Name: "b.example.test", Type: "A", Line: "0"}}, false},
		{"wildcard empty nonterminal", alias("*.example.test", "b.example.test", "0"), []DNSRecord{{Name: "x.b.example.test", Type: "A", Line: "0"}}, false},
		{"delegated target", candidate, []DNSRecord{{Name: "b.example.test", Type: "NS", Line: "0"}, alias("b.example.test", "a.example.test", "0")}, false},
		{"dname boundary", alias("a.example.test", "b.child.example.test", "0"), []DNSRecord{{Name: "child.example.test", Type: "DNAME", Line: "0"}, alias("b.child.example.test", "a.example.test", "0")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.candidate.ConflictsWithTopology(zone, TencentCVM, tc.records); got != tc.want {
				t.Fatalf("loop=%t want=%t", got, tc.want)
			}
		})
	}
}
