package provider

import "testing"

func TestDNSMailExchangeWriteRules(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"00010\tMX.EXAMPLE.NET.", "10 mx.example.net"},
		{"0 mx.example.net", "0 mx.example.net"},
		{"65535 mx.example.net", "65535 mx.example.net"},
		{"65536 mx.example.net", ""},
		{"0 .", ""},
		{"10 192.0.2.2.", ""},
	} {
		if got := NormalizeDNSMailExchange(tc.input); got != tc.want {
			t.Errorf("normalize %q = %q, want %q", tc.input, got, tc.want)
		}
	}
	for _, tc := range []struct {
		vendor, input string
		want          bool
	}{
		{AlibabaECS, "1 mx.example.net", true},
		{AlibabaECS, "50 mx.example.net", true},
		{AlibabaECS, "0 mx.example.net", false},
		{AlibabaECS, "51 mx.example.net", false},
		{TencentCVM, "0 mx.example.net", true},
		{HuaweiECS, "65535 mx.example.net", true},
	} {
		if got := DNSMailExchangeWritable(tc.vendor, tc.input); got != tc.want {
			t.Errorf("%s write %q = %t, want %t", tc.vendor, tc.input, got, tc.want)
		}
	}
}

func TestDNSMailExchangeCreationConflicts(t *testing.T) {
	zone := DNSZoneRef{ID: "100", Name: "example.net"}
	spec := DNSRecordSpec{Name: zone.Name, Type: "MX", Value: "10 mx1.example.net", TTL: 60}
	for _, tc := range []struct {
		vendor, line, value string
		want                bool
	}{
		{TencentCVM, "0", "20 mx1.example.net", true},
		{TencentCVM, "0", "20 mx2.example.net", false},
		{TencentCVM, "other", "20 mx1.example.net", false},
		{AlibabaECS, "default", "0 .", true},
		{AlibabaECS, "default", "20 mx2.example.net", false},
		{HuaweiECS, "", "20 mx2.example.net", true},
	} {
		record := DNSRecord{Name: zone.Name, Type: "MX", Line: tc.line, Values: []string{tc.value}}
		if got := spec.ConflictsWith(zone, tc.vendor, record); got != tc.want {
			t.Errorf("%s existing %q in line %q conflicts=%t, want %t", tc.vendor, tc.value, tc.line, got, tc.want)
		}
	}
}
