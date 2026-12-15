package delivery

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestGatewayReleaseChanges(t *testing.T) {
	t.Parallel()
	route := func(host string, port int) gatewayRoute {
		return gatewayRoute{ID: "managed-" + host, Terminal: true, Match: []map[string][]string{{"host": {host}}},
			Handle: []map[string]any{gatewayProxyHandler(port)}}
	}
	encode := func(routes ...gatewayRoute) []byte {
		t.Helper()
		raw, err := json.Marshal(routes)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := encode(route("first.example.test", 8080), route("second.example.test", 8081))
	after := encode(route("first.example.test", 8080), route("second.example.test", 9081), route("third.example.test", 8082))
	changes, err := gatewayReleaseChanges(before, after, false)
	want := []GatewayReleaseChange{
		{Domain: "second.example.test", Action: "update", Diff: &GatewayRouteDiff{Backend: true}},
		{Domain: "third.example.test", Action: "add", Diff: &GatewayRouteDiff{Backend: true}},
	}
	if err != nil || !reflect.DeepEqual(changes, want) {
		t.Fatalf("unexpected preview: %+v, %v", changes, err)
	}
	for _, candidate := range [][]byte{
		before,
		encode(route("second.example.test", 8081), route("first.example.test", 8080)),
		encode(route("first.example.test", 8080)),
		encode(route("first.example.test", 8080), route("second.example.test", 8081), route("second.example.test", 9081)),
	} {
		if _, err := gatewayReleaseChanges(before, candidate, false); !errors.Is(err, ErrGatewayReleaseIneligible) {
			t.Fatalf("accepted a no-op, a removal or duplicate domain: %s", candidate)
		}
	}
	manual := route("first.example.test", 8080)
	manual.ID = "manual-first"
	managed := route("first.example.test", 8080)
	changes, err = gatewayReleaseChanges(encode(manual), encode(managed), true)
	if err != nil || !reflect.DeepEqual(changes, []GatewayReleaseChange{{Domain: manual.host(), Action: "adopt"}}) {
		t.Fatalf("expected ownership-only change: %+v, %v", changes, err)
	}
	for _, candidate := range [][]byte{
		encode(route(manual.host(), 8081)),
		encode(managed, route("second.example.test", 8081)),
	} {
		if _, err := gatewayReleaseChanges(encode(manual), candidate, true); !errors.Is(err, ErrGatewayReleaseIneligible) {
			t.Fatalf("adoption accepted changes besides ownership: %s", candidate)
		}
	}
}
