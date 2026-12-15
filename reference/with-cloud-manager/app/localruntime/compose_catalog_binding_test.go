package localruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
)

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
	base.KeyVersion = 2
	current, err := entry.bindTarget(base, profile)
	if err != nil {
		t.Fatal(err)
	}
	if current.Generation != legacy.Generation || current.key() == legacy.key() ||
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

func testComposeCatalogKey(project, version, action, runtime, engine, volume string) string {
	return (composeCatalogTarget{Project: project, Version: version, Action: action, Runtime: normalizedComposeRuntime(runtime),
		EngineSHA256: digest([]byte(engine)), Volume: volume, KeyVersion: 2}).key()
}

func TestComposeCatalogSameProjectAndVersionOnTwoEngines(t *testing.T) {
	t.Parallel()
	checkSameComposeVersion(t, "", []string{"", ""})
}

func TestLiveComposeCatalogSameProjectAndVersionOnTwoEngines(t *testing.T) {
	binary := os.Getenv("CMP_TEST_DUAL_COMPOSE_BINARY")
	sockets := []string{os.Getenv("CMP_TEST_DUAL_COMPOSE_FIRST_SOCKET"), os.Getenv("CMP_TEST_DUAL_COMPOSE_SECOND_SOCKET")}
	if binary == "" && sockets[0] == "" && sockets[1] == "" {
		t.Skip("requires two disposable rootless Podman sockets and Compose")
	}
	if !cleanAbsolute(binary) || !cleanAbsolute(sockets[0]) || !cleanAbsolute(sockets[1]) || sockets[0] == sockets[1] {
		t.Fatal("the dual-engine fixture requires two distinct sockets and the Compose binary")
	}
	checkSameComposeVersion(t, binary, sockets)
}

func checkSameComposeVersion(t *testing.T, binary string, sockets []string) {
	t.Helper()
	app := delivery.Application{Name: "site", Version: "v1", Template: "static-site", Title: "Fixture",
		Image: "registry.test/team/web@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/readyz"}
	var cfg collectorConfig
	bundles := make(map[string]delivery.ComposeBundle)
	for i, socket := range sockets {
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
		target := delivery.ComposeTarget{Runtime: "podman", Port: 19080 + i}
		if binary == "" {
			target.EngineID = strings.Repeat(string(rune('1'+i)), 64)
			target.Socket, target.Binary = filepath.Join(root, "podman.sock"), filepath.Join(root, "compose")
		} else {
			engine, err := NativeEngineIdentity(t.Context(), "podman", socket)
			if err != nil {
				t.Fatal(err)
			}
			checkLiveRootlessPodman(t, t.Context(), ComposeProfile{Socket: socket, Runtime: "podman", EngineID: engine})
			target.EngineID, target.Socket, target.Binary = engine, socket, binary
		}
		bundle, err := delivery.PrepareCompose(app, target, root)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ComposeProfiles = append(cfg.ComposeProfiles, bundle.Profile)
		cfg.ComposeCatalog = append(cfg.ComposeCatalog, composeCatalogEntry{
			Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), Actions: []string{"install", "rollback"},
		})
		cfg.PodmanCompose = append(cfg.PodmanCompose, podmanComposeSource{Socket: target.Socket, EngineID: target.EngineID, Projects: []string{app.Name}})
		bundles[target.EngineID] = bundle
	}
	targets, entries, err := composeCatalogEntries(t.Context(), cfg)
	if err != nil || len(targets) != 4 || len(entries) != 4 {
		t.Fatalf("same-name catalog did not retain both engines: %d targets, %v", len(targets), err)
	}
	for engine, bundle := range bundles {
		key := testComposeCatalogKey(app.Name, app.Version, "install", "podman", engine, "")
		target := targets[key]
		if target.EngineSHA256 != digest([]byte(engine)) || entries[key].Bundle != filepath.Join(filepath.Dir(bundle.Profile), "bundle.json") {
			t.Fatal("catalog target addressed the wrong engine")
		}
		legacy := target
		legacy.KeyVersion, legacy.EngineSHA256 = 0, ""
		input := composeCatalogInput{Profile: target.legacyKey(), Generation: target.Generation}
		if matched, found := targets.matchInput(input); !found || matched != target {
			t.Fatal("old pending request did not retain its generation binding")
		}
		if matched, found := targets.matchApproval(legacy, target.EngineSHA256); !found || matched != target {
			t.Fatal("old approval did not retain its resolved engine binding")
		}
		resolved, err := describeComposePlan(ComposeProfile{Project: app.Name, Version: app.Version, Runtime: "podman", EngineID: engine},
			"install", []byte(`{"name":"site","services":{"web":{}}}`))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := json.Marshal(composeCatalogManifest{Target: target, Resolved: resolved,
			InstancesSHA: target.Generation, DependenciesSHA: target.Generation, Images: []composeCatalogImage{{"web", app.Image}}})
		if err != nil {
			t.Fatal(err)
		}
		plan := OperationPlan{Kind: "compose", Target: app.Name, Version: app.Version, Action: "install",
			Manifest: string(manifest), ArtifactSHA256: resolved.ArtifactDigest(), BaselineSHA256: target.Generation}
		plan.SHA256 = plan.composeCatalogFingerprint()
		profile, err := findComposeProfile(cfg, plan)
		if err != nil || profile.EngineID != engine || profile.Socket != bundle.Target.Socket || profile.Directory != filepath.Dir(bundle.Profile) {
			t.Fatalf("approved plan resolved to the wrong profile: %v", err)
		}
		if binary != "" {
			raw, err := profile.run(t.Context(), "config", "--format", "json")
			if err != nil {
				t.Fatal(err)
			}
			observed, err := describeComposePlan(profile, plan.Action, raw)
			if err != nil || observed.EngineSHA256 != target.EngineSHA256 {
				t.Fatalf("live Compose plan used the wrong engine: %v", err)
			}
		}
	}
	unbound := OperationPlan{Kind: "compose", Target: app.Name, Version: app.Version, Action: "install"}
	if _, err := findComposeProfile(cfg, unbound); !errors.Is(err, ErrConflict) {
		t.Fatalf("unbound operation selected among two engines: %v", err)
	}
}
