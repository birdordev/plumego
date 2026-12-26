package telemetry

import "testing"

func TestRedactFieldsAcceptsExtraSensitiveKeys(t *testing.T) {
	fields := RedactFields(map[string]any{
		"api_key":  "secret",
		"password": "p4ss",
	}, "api_key")
	if fields["api_key"] != "***" || fields["password"] != "***" {
		t.Fatalf("expected default and extra sensitive keys to be redacted, got %v", fields)
	}
}

func TestRequestCredentialRedaction(t *testing.T) {
	for _, owned := range []bool{false, true} {
		headers := map[string]any{"Proxy-Authorization": "private", "Cookie": "private", "Set-Cookie": "private", "X-API-Key": "private", "api_key": "private", "apiKey": "private", "content-type": "text/plain"}
		fields := map[string]any{"headers": []any{headers}, " Authorization ": "private"}
		var out map[string]any
		if owned {
			out = RedactOwnedFields(fields)
		} else {
			out = RedactFields(fields)
		}
		if out[" Authorization "] != "***" {
			t.Fatalf("owned=%t: authorization not masked", owned)
		}
		nested := out["headers"].([]any)[0].(map[string]any)
		for k := range headers {
			want := "***"
			if k == "content-type" {
				want = "text/plain"
			}
			if nested[k] != want {
				t.Errorf("owned=%t: unexpected value for %s", owned, k)
			}
		}
		if headers["Cookie"] != "private" || (!owned && fields[" Authorization "] != "private") {
			t.Fatal("redaction modified borrowed data")
		}
	}
}
