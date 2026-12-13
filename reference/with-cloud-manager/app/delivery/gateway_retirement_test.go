//go:build linux || darwin

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type retirementTestTransport func(*http.Request) (*http.Response, error)

func (transport retirementTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestGatewayReclaimsOnlyAfterProtectedStop(t *testing.T) {
	fixture := prepareRecoveryPointFixture(t)
	point, err := RecordSiteRecoveryPoint(t.Context(), fixture.input)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := ReadComposeBundle(fixture.profile.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	host := "retire.example.test"
	g := &Gateway{profile: GatewayProfile{Name: "sites", Version: "v1", Lifecycle: "retire", RetireDomains: []string{host},
		Retirement: &GatewayRetirement{Bundle: fixture.profile.Bundle, Repository: fixture.profile.Repository, RecoveryPoint: point.Point.ID,
			RecoverySHA256: point.SHA256, StopSHA256: strings.Repeat("a", 64), StopArtifactSHA256: strings.Repeat("b", 64), ReclaimRuntime: true}},
		retiring: bundle, routes: []byte("[]")}
	route := gatewayRoute{ID: g.routePrefix() + host, Match: []map[string][]string{{"host": {host}}}, Terminal: true,
		Handle: []map[string]any{{"handler": "reverse_proxy", "upstreams": []map[string]string{{"dial": "127.0.0.1:" + strconv.Itoa(bundle.Target.Port)}}}}}
	original, err := json.Marshal([]gatewayRoute{route})
	if err != nil {
		t.Fatal(err)
	}
	applied := false
	g.client = &http.Client{Transport: retirementTestTransport(func(req *http.Request) (*http.Response, error) {
		tag := strconv.Quote(req.URL.Path + " one")
		status := 200
		if req.Method == "PATCH" {
			if req.Header.Get("If-Match") != tag {
				status = 412
			} else {
				applied = true
			}
		}
		body := original
		if applied {
			body = []byte("[]")
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Etag": {tag}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	approved, err := g.Plan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stopped, cleaned := false, false
	stop := func(ctx context.Context, _ GatewayRetirementWorkload, write bool, authorize func(context.Context) error) (string, bool) {
		if write {
			if !applied || authorize(ctx) != nil {
				return "", false
			}
			stopped = true
			return "stopped", true
		}
		if stopped {
			return "stopped", false
		}
		return "running", false
	}
	reclaim := func(ctx context.Context, _ GatewayRetirementWorkload, write bool, authorize func(context.Context) error) (string, bool) {
		if write {
			if !applied || !stopped || authorize(ctx) != nil {
				return "", false
			}
			cleaned = true
			return "reclaimed", true
		}
		if cleaned {
			return "reclaimed", false
		}
		return "pending", false
	}
	calls := 0
	denied := errors.New("reclamation authorization revoked")
	denyCleanup := func(context.Context) error {
		calls++
		if calls == 3 {
			return denied
		}
		return nil
	}
	if ready, changed, err := g.ExecuteRetirement(t.Context(), approved, true, denyCleanup, stop, reclaim); ready || !changed || !stopped || cleaned || !errors.Is(err, denied) {
		t.Fatalf("partial retirement did not hold resource reclamation or report revoked authorization: %v", err)
	}
	if ready, changed, err := g.ExecuteRetirement(t.Context(), approved, false, nil, stop, reclaim); ready || changed || err != nil {
		t.Fatal("read-only reconciliation applied cleanup or marked it complete")
	}
	authorized := func(context.Context) error { return nil }
	if ready, changed, err := g.ExecuteRetirement(t.Context(), approved, true, authorized, stop, reclaim); !ready || !changed || !cleaned || err != nil {
		t.Fatal("authorized retirement did not finish cleanup")
	}
	if _, err := VerifySiteRecoveryPoint(t.Context(), fixture.profile.Repository, point.Point.ID, point.SHA256); err != nil {
		t.Fatal("runtime reclamation did not preserve the protected recovery point")
	}
}
