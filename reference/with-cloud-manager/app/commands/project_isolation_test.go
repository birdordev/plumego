package commands

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestProjectIsolationRejectsInvalidInputBeforeTraffic(t *testing.T) {
	const base = "https://sandbox.example.test"
	const token = "fixture-primary-token"
	const peer = "fixture-peer-token"
	const manifest = `{"version":1,"api_base":"https://sandbox.example.test","targets":[
		{"tenant":"a","project":"p","account":"tc","region":"ap-guangzhou","instance":"ins-a","operation":"op-a","batch":"batch-a","console_grant":"grant-a"},
		{"tenant":"b","project":"p","account":"tc","region":"ap-guangzhou","instance":"ins-b","operation":"op-b","batch":"batch-b","console_grant":"grant-b"}]}`
	for _, item := range []struct{ name, body, token string }{
		{"same-token", manifest, token},
		{"missing-peer", manifest, ""},
		{"different-address", strings.Replace(manifest, base, "https://other.example.test", 1), peer},
		{"same-tenant", strings.Replace(manifest, `"tenant":"b"`, `"tenant":"a"`, 1), peer},
		{"shared-operation-witness", strings.Replace(manifest, `"operation":"op-b"`, `"operation":"op-a"`, 1), peer},
		{"invalid-segment", strings.Replace(manifest, `"project":"p"`, `"project":"../p"`, 1), peer},
		{"duplicate-key", strings.Replace(manifest, `"version":1`, `"version":1,"version":1`, 1), peer},
		{"embedded-token", strings.Replace(manifest, `"version":1`, `"version":1,"token":"unapproved"`, 1), peer},
	} {
		t.Run(item.name, func(t *testing.T) {
			transport := preflightRoundTrip(func(*http.Request) (*http.Response, error) {
				t.Error("invalid input reached the network")
				return nil, errors.New("network was called")
			})
			var out bytes.Buffer
			if err := RunProjectIsolation(t.Context(), nil, base, token, item.token, strings.NewReader(item.body), &out, transport); err == nil || out.Len() != 0 {
				t.Fatalf("invalid input produced evidence: %v %s", err, out.Bytes())
			}
		})
	}
}
