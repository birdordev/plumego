package provider

import "testing"

func TestParseTencentCLBTLS(t *testing.T) {
	settings, ok := ParseTencentCLBTLS("ssl_protocols TLSv1.3\tTLSv1.2;\r\n ssl_ciphers HIGH:!aNULL:!MD5;\n")
	if !ok || settings != (TencentCLBTLSSettings{Protocols: "TLSv1.2 TLSv1.3", Ciphers: "HIGH:!aNULL:!MD5"}) {
		t.Fatalf("unexpected TLS settings: %+v, %t", settings, ok)
	}
	for _, content := range []string{
		"", "ssl_protocols TLSv1.2", "ssl_protocols TLSv1.2;;", "ssl_protocols TLSv1.2 TLSv1.2;", "ssl_protocols TLSv1.4;",
		"ssl_ciphers HIGH::!MD5;", "ssl_ciphers HIGH:!;", "ssl_ciphers HIGH:!MD5 # unexpected;", "ssl_protocols TLSv1.2; ssl_ciphers HIGH; ssl_ciphers LOW;",
		"ssl_protocols TLSv1.2; client_max_body_size 8m;", "ssl_protocols TLSv1.2; ssl_early_data on;", "ssl_ciphers H\x00IGH;",
	} {
		if _, ok := ParseTencentCLBTLS(content); ok {
			t.Errorf("accepted unreviewable TLS config %q", content)
		}
	}
}
