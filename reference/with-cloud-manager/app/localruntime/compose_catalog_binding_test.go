package localruntime

import "testing"

func TestComposeCatalogAdvertisedEnginePreservesExistingApprovals(t *testing.T) {
	t.Parallel()
	entry := composeCatalogEntry{}
	profile := ComposeProfile{EngineID: "engine-one", Runtime: "podman"}
	base := composeCatalogTarget{Project: "site", Version: "v1", Runtime: "podman", Action: "rollback"}
	engine := digest([]byte(profile.EngineID))
	legacy, err := entry.bindTarget(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	base.EngineSHA256 = engine
	current, err := entry.bindTarget(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	if current.Generation != legacy.Generation || current.key() != legacy.key() ||
		!current.matchesApproval(legacy, engine) || !current.matchesApproval(current, engine) {
		t.Fatal("advertising the engine changed or invalidated an existing approval")
	}
	other := digest([]byte("engine-two"))
	if current.matchesApproval(legacy, other) || current.matchesApproval(current, other) || legacy.matchesApproval(current, engine) {
		t.Fatal("an approval held after replacing or withdrawing engine evidence")
	}
	profile.EngineID = "engine-two"
	if _, err := entry.bindTarget(base, profile); err == nil {
		t.Fatal("a catalog target accepted a different engine profile")
	}
}
