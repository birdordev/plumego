package localruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPodmanComposeInventoryConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "collector.json")
	cfg := collectorConfig{TokenFile: filepath.Join(dir, "token"), PodmanCompose: []podmanComposeSource{{
		Socket: filepath.Join(dir, "podman.sock"), EngineID: strings.Repeat("a", 64), Projects: []string{"inventory"},
	}}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readCollectorConfig(path)
	if err != nil || len(loaded.PodmanCompose) != 1 || loaded.managedOperations() {
		t.Fatalf("read-only Podman Compose collector rejected or enabled writes: %v", err)
	}
}

func TestLivePodmanComposeInventory(t *testing.T) {
	socket := os.Getenv("CMP_TEST_PODMAN_COMPOSE_INVENTORY_SOCKET")
	if socket == "" {
		t.Skip("set the rootless Podman acceptance socket")
	}
	ctx := t.Context()
	project := os.Getenv("CMP_TEST_PODMAN_COMPOSE_INVENTORY_PROJECT")
	expected := os.Getenv("CMP_TEST_PODMAN_COMPOSE_INVENTORY_STATE")
	if !validLabel.MatchString(project) || (expected != "running" && expected != "stopped") {
		t.Fatal("set the allowed Compose project and the expected container state")
	}
	engine, err := NativeEngineIdentity(ctx, "podman", socket)
	if err != nil {
		t.Fatal(err)
	}
	checkLiveRootlessPodman(t, ctx, ComposeProfile{Socket: socket, EngineID: engine, Runtime: "podman"})
	source := podmanComposeSource{Socket: socket, EngineID: engine, Projects: []string{project}}
	cfg := collectorConfig{PodmanCompose: []podmanComposeSource{source}}
	items, err := collectRuntime(ctx, cfg)
	if err != nil || len(items) != 6 || !(Report{Sequence: 1, Resources: &items}).valid() {
		t.Fatalf("invalid live Podman Compose snapshot (%d objects): %v", len(items), err)
	}
	byKind := make(map[string]Resource, len(items))
	for _, item := range items {
		if item.Runtime != "podman" || strings.Contains(item.Name, "outside-scope") {
			t.Fatalf("unexpected inventory item: %+v", item)
		}
		byKind[item.Kind] = item
	}
	root := byKind["podman-engine"]
	app := byKind["compose-project"]
	svc := byKind["compose-service"]
	if root.ID == "" || app.Name != project || app.State != expected || app.Parent != root.ID || app.ComposeEngineSHA256 != digest([]byte(engine)) ||
		svc.Parent != app.ID || svc.State != expected || byKind["container"].Parent != svc.ID ||
		byKind["container"].State != expected ||
		byKind["volume"].Name != "data" || byKind["volume"].Parent != app.ID ||
		byKind["network"].Name != "default" || byKind["network"].Parent != app.ID {
		t.Fatalf("unexpected Compose topology or state: %+v", byKind)
	}
	cfg.PodmanCompose[0].EngineID = strings.Repeat("a", 64)
	if items, err := collectRuntime(ctx, cfg); items != nil || !errors.Is(err, errObservation) {
		t.Fatalf("inventory accepted mismatched Podman identity: %v, %v", items, err)
	}
}
