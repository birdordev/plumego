package localruntime

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestComposeConfigDiffShowsSafeChangesAndMasksValues(t *testing.T) {
	read := func(raw string) map[string]any {
		t.Helper()
		var result map[string]any
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := read(`{"name":"shop","networks":{"old":null},"services":{"web":{"environment":{"SITE_TITLE":"Old title","SECRET_TOKEN":"private-old"},"command":["sensitive command"]}}}`)
	after := read(`{"name":"shop","networks":{"new":null},"services":{"web":{"environment":{"SITE_TITLE":"New title","SECRET_TOKEN":"private-new"},"command":["different sensitive command"],"ports":[{"published":"18080"}]}}}`)
	changes := appendComposeConfigChanges(nil, "", before, after)
	expected := []composeConfigChange{
		{Path: "/networks/new", Change: "added"}, {Path: "/networks/old", Change: "removed"},
		{Path: "/services/web/command", Change: "changed"}, {Path: "/services/web/environment", Change: "changed"},
		{Path: "/services/web/environment/SITE_TITLE", Change: "changed", Before: "Old title", After: "New title"},
		{Path: "/services/web/ports", Change: "added"},
	}
	if !slices.Equal(changes, expected) {
		t.Fatalf("unexpected configuration changes: %+v", changes)
	}
	before, after = nil, nil
	if changes := appendComposeConfigChanges(nil, "", before, after); len(changes) != 0 {
		t.Fatal("identical configuration produced a diff")
	}
	valid := composeConfigDiff{Baseline: "verified", CurrentVersion: "v1", Changes: expected}
	if !valid.valid("recreate", strings.Repeat("a", 64)) {
		t.Fatal("safe configuration changes were rejected")
	}
	forged := valid
	forged.Changes = slices.Clone(valid.Changes)
	forged.Changes[2].Before = "sensitive command"
	if forged.valid("recreate", strings.Repeat("a", 64)) {
		t.Fatal("accepted a value from a site-only command field")
	}
}

func TestComposeDiffShowsUnavailableBaselineWithoutPretendingItWasEmpty(t *testing.T) {
	raw := []byte(`{"name":"site","services":{"web":{"image":"registry.example.test/team/app@sha256:` + strings.Repeat("a", 64) + `"}}}`)
	profile := ComposeProfile{Project: "site", Version: "v2"}
	plan, err := describeComposePlan(profile, "recreate", raw)
	if err != nil {
		t.Fatal(err)
	}
	st := composeCatalogState{configuration: strings.Repeat("b", 64), version: "v1"}
	diff, err := previewComposeDiff(t.Context(), collectorConfig{}, plan, profile, st, raw)
	if err != nil || diff.Baseline != "unavailable" || diff.CurrentVersion != "" || len(diff.Changes) != 0 {
		t.Fatalf("unverified baseline was reported as known: %+v, %v", diff, err)
	}
	st.configuration = plan.ConfigSHA256
	diff, err = previewComposeDiff(t.Context(), collectorConfig{}, plan, profile, st, raw)
	if err != nil || diff.Baseline != "verified" || diff.CurrentVersion != "v2" || len(diff.Changes) != 0 {
		t.Fatalf("unchanged verified configuration was not recognized: %+v, %v", diff, err)
	}
}
