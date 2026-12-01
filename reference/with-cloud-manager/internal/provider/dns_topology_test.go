package provider

import "testing"

func TestDNSAliasDependencyTopology(t *testing.T) {
	zone := DNSZoneRef{ID: "test-zone", Name: "example.test"}
	record := func(owner, typ, line string, values ...string) DNSRecord {
		return DNSRecord{Name: owner, Type: typ, Line: line, Values: values, Status: "enable"}
	}
	mail := record("example.test", "MX", "0", "10 mail.example.test")
	alias := record("mail.example.test", "CNAME", "0", "outside.test")
	defaultWildcard := record("*.example.test", "CNAME", "0", "outside.test")
	nameserver := record("child.example.test", "NS", "0", "mail.example.test")
	defaultAddress := record("mail.example.test", "A", "0", "192.0.2.44")
	viewAlias := record(alias.Name, "CNAME", "view-a", "outside.test")
	viewAddress := record(alias.Name, "A", "view-a", "192.0.2.44")
	viewMail := record(mail.Name, "MX", "view-a", "20 other.example.test")
	viewBMail := record(mail.Name, "MX", "view-b", mail.Values[0])
	disabled := mail
	disabled.Status = "disable"
	for _, tc := range []struct {
		name     string
		proposed DNSRecord
		records  []DNSRecord
		want     bool
	}{
		{"mx points to alias", mail, []DNSRecord{alias}, true},
		{"mx points to address", mail, []DNSRecord{defaultAddress}, false},
		{"mx points to wildcard alias", mail, []DNSRecord{defaultWildcard}, true},
		{"mx exact address suppresses wildcard", mail, []DNSRecord{defaultWildcard, defaultAddress}, false},
		{"mx uses default cname fallback", viewBMail, []DNSRecord{alias}, true},
		{"mx uses separate line", viewBMail, []DNSRecord{viewAlias}, false},
		{"default mx exposed on view without override", mail, []DNSRecord{defaultAddress, viewAlias}, true},
		{"explicit mx overrides default in affected view", mail, []DNSRecord{viewAlias, viewMail}, false},
		{"mx target redirected by dname", record(mail.Name, "MX", "0", "10 mx.mail.example.test"), []DNSRecord{record(alias.Name, "DNAME", "0")}, true},
		{"mx target below delegation", record(mail.Name, "MX", "0", "10 ns.child.example.test"), []DNSRecord{nameserver, record("ns.child.example.test", "CNAME", "0", "outside.test")}, false},
		{"external cname target still breaks mail", alias, []DNSRecord{mail}, true},
		{"external cname target still breaks delegation", alias, []DNSRecord{nameserver}, true},
		{"wildcard breaks delegation", defaultWildcard, []DNSRecord{nameserver}, true},
		{"existing address shields reference from wildcard", defaultWildcard, []DNSRecord{mail, defaultAddress}, false},
		{"disabled mx ignored", alias, []DNSRecord{disabled}, false},
		{"mx owner below delegation ignored", alias, []DNSRecord{record("child.example.test", "NS", "0", "outside.test"), record("hidden.child.example.test", "MX", "0", mail.Values[0])}, false},
		{"inert ns below delegation ignored", alias, []DNSRecord{record("child.example.test", "NS", "0", "outside.test"), record("hidden.child.example.test", "NS", "0", alias.Name)}, false},
		{"cname and mx on separate lines", viewAlias, []DNSRecord{viewBMail}, false},
		{"mx line override shields target", viewAlias, []DNSRecord{mail, viewMail}, false},
		{"different record type leaves default mx visible", viewAlias, []DNSRecord{mail, record(mail.Name, "A", "view-a", "192.0.2.42")}, true},
		{"explicit address shields view from default cname", alias, []DNSRecord{record(mail.Name, "MX", "view-a", mail.Values[0]), viewAddress}, false},
		{"candidate replaces prior mx", DNSRecord{ID: "one", Name: mail.Name, Type: "MX", Line: "0", Values: []string{"10 outside.test", "20 other.example.test"}}, []DNSRecord{{ID: "one", Name: mail.Name, Type: "MX", Line: "0", Values: mail.Values}, alias}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.proposed.ConflictsWithTopology(zone, TencentCVM, tc.records); got != tc.want {
				t.Fatalf("conflict=%t want=%t", got, tc.want)
			}
		})
	}
}
