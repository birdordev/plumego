package main

import (
	"strings"
	"testing"
)

func TestRepeatedReferencesKeepPerCandidateDiagnostics(t *testing.T) {
	calls := map[string]int{}
	lookup := func(ref string) bool { calls[ref]++; return ref == "present" }
	resolve := cachedResolver(lookup)
	for _, module := range []string{"x/data", "x/ai"} {
		c := candidate{Module: module, ReleaseRefs: []string{"present", " missing ", " "}}
		got := releaseRefViolations(c, resolve)
		if len(got) != 1 || !strings.Contains(got[0], module) || !strings.Contains(got[0], "missing") {
			t.Fatalf("%s: %v", module, got)
		}
	}
	if len(calls) != 2 || calls["present"] != 1 || calls["missing"] != 1 {
		t.Fatalf("lookups: %v", calls)
	}
	if cachedResolver(lookup)("missing") || calls["missing"] != 2 {
		t.Fatal("cache outlived the check")
	}
}
