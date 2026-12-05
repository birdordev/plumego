package provider

import "testing"

func TestCanonicalSecurityRuleCIDR(t *testing.T) {
	for _, tc := range []struct{ raw, cidr, family string }{
		{"192.0.2.0/24", "192.0.2.0/24", "IPv4"},
		{"2001:0DB8:ABCD:0000:0000:0000:0000:0000/48", "2001:db8:abcd::/48", "IPv6"},
		{"::/0", "::/0", "IPv6"},
		{"2001:db8::1/128", "2001:db8::1/128", "IPv6"},
		{"192.0.2.1/24", "", ""},
		{"2001:db8::1/64", "", ""},
		{"::ffff:192.0.2.0/120", "", ""},
		{"fe80::%ens3/64", "", ""},
		{"2001:db8::/129", "", ""},
	} {
		cidr := CanonicalSecurityRuleCIDR(tc.raw)
		rule := SecurityRule{Direction: "egress", Protocol: "udp", FromPort: 1000, ToPort: 1010, RemoteCIDR: cidr}
		if cidr != tc.cidr || rule.Family() != tc.family || rule.Valid() != (tc.cidr != "") {
			t.Errorf("%q: cidr=%q family=%q valid=%t", tc.raw, cidr, rule.Family(), rule.Valid())
		}
	}
}
