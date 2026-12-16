package delivery

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRemoteRetentionRequiresEachProtectedManifest(t *testing.T) {
	first := RemoteRetirementRef{"site", strings.Repeat("a", 64)}
	second := RemoteRetirementRef{"site", strings.Repeat("b", 64)}
	missing := RemoteRetirementRef{"other", first.ManifestSHA256}
	plan := RemoteRetentionPlan{
		Policy:     RemoteRetentionPolicy{Protected: []RemoteRetirementRef{missing, first, second}},
		Protected:  []SnapshotRetentionEntry{{ID: first.ID, ManifestSHA256: first.ManifestSHA256}},
		Unverified: []RemoteRetirementRef{second},
		Pending:    []SnapshotRetentionEntry{{ID: missing.ID, ManifestSHA256: missing.ManifestSHA256}},
	}
	plan.checkProtection()
	if !slices.Equal(plan.UnresolvedProtected, []RemoteRetirementRef{missing, second}) {
		t.Fatalf("未核实的保护项不符：%v", plan.UnresolvedProtected)
	}
	plan.Policy.Protected = []RemoteRetirementRef{first}
	plan.checkProtection()
	body, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.UnresolvedProtected) != 0 || strings.Contains(string(body), "unresolved_protected") {
		t.Fatal("已满足保护要求的预览不应增加字段")
	}
}
