package delivery

import (
	"strings"
	"testing"
)

func TestGatewayRequestRuleRejectsUnsafePredicates(t *testing.T) {
	for _, rule := range []GatewayRequestRule{
		{ID: "test", PathPrefix: "/forms", Headers: map[string]string{"Authorization": "fixture"}},
		{ID: "test", PathPrefix: "/forms", Headers: map[string]string{"X-Forwarded-For": "fixture"}},
		{ID: "test", PathPrefix: "/forms", Headers: map[string]string{"X-Mode": "*"}},
		{ID: "test", PathPrefix: "/forms", Headers: map[string]string{"X-Mode": "beta", "x-mode": "stable"}},
		{ID: "test", PathPrefix: "/forms", Query: map[string]string{"access_token": "fixture"}},
		{ID: "test", PathPrefix: "/forms", Query: map[string]string{"mode": "{http.request.uri}"}},
		{ID: "test", PathPrefix: "/forms", Query: map[string]string{"mode": strings.Repeat("a", 129)}},
		{ID: "test", PathPrefix: "/forms/*"},
		{ID: "test", PathPrefix: "/forms", Methods: []string{"get"}},
	} {
		if err := validateGatewayRequestRules([]GatewayRequestRule{rule}); err == nil {
			t.Errorf("accepted unsafe request predicate: %+v", rule)
		}
	}
	valid := GatewayRequestRule{ID: "test", PathPrefix: "/forms", Headers: map[string]string{"X-Mode": "preview"}}
	if err := validateGatewayRequestRules([]GatewayRequestRule{valid}); err != nil {
		t.Fatal(err)
	}
	if err := validateGatewayRequestRules([]GatewayRequestRule{valid, valid}); err == nil {
		t.Fatal("accepted duplicate rule IDs within a policy")
	}
}

func TestGatewayRequestRulePreservesHealthProbe(t *testing.T) {
	policy := GatewayAccessPolicy{DenyRequests: []GatewayRequestRule{{ID: "probe", PathPrefix: "/health", Methods: []string{"GET"}}}}
	if policy.permitsHealthProbe("/health/ready") {
		t.Fatal("matched health probe was accepted")
	}
	if !policy.permitsHealthProbe("/health-other") {
		t.Fatal("adjacent health probe was blocked")
	}
	policy.DenyRequests[0].Methods = []string{"POST"}
	if !policy.permitsHealthProbe("/health/ready") {
		t.Fatal("method-specific rule blocked a GET health probe")
	}
}
