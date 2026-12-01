package provider

import "testing"

func TestAlibabaClassicListenerAddress(t *testing.T) {
	for _, tc := range []struct {
		id       string
		protocol string
		port     int
	}{
		{id: "lb-parent.tcp.1", protocol: "TCP", port: 1},
		{id: "lb-parent.udp.65535", protocol: "UDP", port: 65535},
		{id: "lb-parent.http.80", protocol: "HTTP", port: 80},
		{id: "lb-parent.https.443", protocol: "HTTPS", port: 443},
		{id: "lb-other.tcp.443"},
		{id: "lb-parent.tcp.0"},
		{id: "lb-parent.tcp.0443"},
		{id: "lb-parent.tcp.65536"},
		{id: "lb-parent.grpc.443"},
		{id: "lb-parent.tcp.443.444"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			protocol, port, ok := AlibabaClassicListenerAddress("lb-parent", tc.id)
			if ok != (tc.port > 0) || protocol != tc.protocol || port != tc.port {
				t.Fatalf("listener address = (%q, %d, %t), want (%q, %d)", protocol, port, ok, tc.protocol, tc.port)
			}
		})
	}
}
