package kubernetes

import "testing"

func TestCanonicalEndpointAddress(t *testing.T) {
	for _, sample := range []struct {
		family, raw, want string
	}{
		{family: "IPv4", raw: "192.0.2.10", want: "192.0.2.10"},
		{family: "IPv6", raw: "2001:0DB8:0:0:0:0:0:1", want: "2001:db8::1"},
		{family: "FQDN", raw: "Server.Example.Test.", want: "server.example.test"},
		{family: "IPv4", raw: "2001:db8::1"},
		{family: "IPv6", raw: "192.0.2.10"},
		{family: "IPv6", raw: "::ffff:192.0.2.10"},
		{family: "IPv6", raw: "fe80::1%eth0"},
		{family: "FQDN", raw: "https://server.example.test"},
	} {
		value, valid := canonicalEndpointAddress(sample.family, sample.raw)
		if valid != (sample.want != "") || (valid && value != sample.want) {
			t.Fatalf("地址 %s %q 的归一化结果为 %q，是否有效 %t", sample.family, sample.raw, value, valid)
		}
	}
}
