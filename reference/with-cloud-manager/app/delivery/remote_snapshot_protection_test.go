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

func TestRepositoryProtectionIsScopedAndRequiresExactManifest(t *testing.T) {
	first := RemoteRetirementRef{"a", strings.Repeat("a", 64)}
	second := RemoteRetirementRef{"b", strings.Repeat("b", 64)}
	other := RemoteRetirementRef{"c", strings.Repeat("c", 64)}
	objects := map[remoteSnapshotKey]remoteSnapshotObjects{
		{id: first.ID, checksum: second.ManifestSHA256}:  {manifest: true, payload: true},
		{id: second.ID, checksum: second.ManifestSHA256}: {retirement: true},
	}
	policy := SnapshotRepositoryPolicy{Protected: []SnapshotRetentionPin{
		SnapshotRetentionPin(first), SnapshotRetentionPin(second), SnapshotRetentionPin(other),
	}}
	if repositoryProtection(nil, nil, objects) != nil || repositoryProtection(&policy, nil, nil) != nil {
		t.Fatal("无关联编号时不应改变预览")
	}
	plan := RemoteRetentionPlan{
		Policy:              RemoteRetentionPolicy{Protected: []RemoteRetirementRef{second}},
		RepositoryProtected: repositoryProtection(&policy, nil, objects),
		Protected:           []SnapshotRetentionEntry{{ID: first.ID, ManifestSHA256: second.ManifestSHA256}},
	}
	plan.checkProtection()
	want := []RemoteRetirementRef{first, second}
	if !slices.Equal(plan.RepositoryProtected, want) || !slices.Equal(plan.UnresolvedProtected, want) {
		t.Fatalf("摘要错配、退役标记或重复保护判断错误：%+v", plan)
	}
	plan.Protected = append(plan.Protected, SnapshotRetentionEntry{ID: first.ID, ManifestSHA256: first.ManifestSHA256})
	plan.checkProtection()
	if !slices.Equal(plan.UnresolvedProtected, []RemoteRetirementRef{second}) {
		t.Fatalf("保护项核对错误：%+v", plan)
	}
}
