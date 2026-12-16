package localruntime

import (
	"maps"
	"testing"
)

func TestParseHostServiceRestarts(t *testing.T) {
	states := map[string]string{"clean.service": "unknown", "recovering.service": "unknown", "missing.service": "unknown", "old.service": "unknown", "invalid.service": "unknown"}
	body := []byte(`Id=clean.service
LoadState=loaded
ActiveState=active
NRestarts=0

Id=recovering.service
LoadState=loaded
ActiveState=activating
NRestarts=5

Id=missing.service
LoadState=not-found
ActiveState=inactive
NRestarts=0

Id=old.service
LoadState=loaded
ActiveState=active

Id=invalid.service
LoadState=loaded
ActiveState=active
NRestarts=4294967296

Id=unexpected.service
LoadState=loaded
ActiveState=active
NRestarts=1
`)
	got := parseHostServices(body, states)
	if !maps.Equal(got, map[string]uint32{"clean.service": 0, "recovering.service": 5}) ||
		states["missing.service"] != "unavailable" || states["old.service"] != "active" {
		t.Fatalf("unexpected service sample: %v %v", states, got)
	}
	details := HostDetails{Services: states, ServiceRestarts: got}
	if !details.valid() {
		t.Fatalf("valid service sample rejected: %+v", details)
	}
	got["missing.service"] = 0
	if details.valid() {
		t.Fatal("accepted a restart count for an unavailable service")
	}
}
