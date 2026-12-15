package delivery

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestGatewayReleaseDiffSeparatesRuleChangesFromTheBackend(t *testing.T) {
	t.Parallel()
	const domain = "console.example.test"
	const privateValue = "private-fixture-match"
	one := GatewayRequestRule{ID: "write-form", PathPrefix: "/form", Methods: []string{"POST"}, BodyContains: privateValue}
	two := GatewayRequestRule{ID: "reports", PathPrefix: "/reports", Headers: map[string]string{"X-Report": privateValue}}
	three := GatewayRequestRule{ID: "other", PathPrefix: "/other"}
	config := func(port int, terminal bool, rules ...GatewayRequestRule) []byte {
		t.Helper()
		routes := (GatewayAccessPolicy{LogBlocks: true, DenyRequests: rules}).blockRoutes("site")
		handles := []map[string]any{
			{"handler": "subroute", "routes": routes}, gatewayProxyHandler(port),
		}
		raw, err := json.Marshal([]gatewayRoute{{ID: "managed-site", Terminal: terminal,
			Match: []map[string][]string{{"host": {domain}}}, Handle: handles}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := config(8080, true, one, two, three)
	edited := one
	edited.BodyContains = privateValue + "-updated"
	for _, tc := range []struct {
		name  string
		after []byte
		want  GatewayRouteDiff
	}{
		{"one replaced", config(8080, true, edited, two, three),
			GatewayRouteDiff{Access: &GatewayAccessDiff{Before: 3, After: 3, Added: 1, Removed: 1}}},
		{"combined order and origin", config(8081, true, three, two, one),
			GatewayRouteDiff{Backend: true, Access: &GatewayAccessDiff{Before: 3, After: 3, Reordered: true}}},
		{"compensating replacement and reordering", config(8080, true, three, two, edited),
			GatewayRouteDiff{Access: &GatewayAccessDiff{Before: 3, After: 3, Added: 1, Removed: 1, Reordered: true}}},
		{"route behavior only", config(8080, false, one, two, three), GatewayRouteDiff{Routing: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changes, err := gatewayReleaseChanges(before, tc.after, false)
			if err != nil || !reflect.DeepEqual(changes, []GatewayReleaseChange{{Domain: domain, Action: "update", Diff: &tc.want}}) {
				t.Fatalf("unexpected decision: %+v, expected %+v, error: %v", changes, tc.want, err)
			}
			raw, err := json.Marshal(changes)
			if err != nil || strings.Contains(string(raw), privateValue) || strings.Contains(string(raw), "127.0.0.1") {
				t.Fatalf("unsafe route diff: %s, %v", raw, err)
			}
		})
	}
}

func TestGatewayReleaseDiffRejectsInconsistentEvidence(t *testing.T) {
	t.Parallel()
	for _, diff := range []*GatewayRouteDiff{
		{},
		{Access: &GatewayAccessDiff{Before: 2, After: 1}},
		{Access: &GatewayAccessDiff{Before: 1, After: 1, Reordered: true}},
		{Access: &GatewayAccessDiff{Before: 0, After: 23, Added: 23}},
	} {
		if ValidGatewayReleaseChanges([]GatewayReleaseChange{{Domain: "example.test", Action: "update", Diff: diff}}) {
			t.Fatalf("accepted invalid route evidence: %+v", diff)
		}
	}
	if ValidGatewayReleaseChanges([]GatewayReleaseChange{
		{Domain: "one.example.test", Action: "add", Diff: &GatewayRouteDiff{Backend: true}},
		{Domain: "two.example.test", Action: "update"},
	}) {
		t.Fatal("accepted mixed legacy and detailed route changes")
	}
}
