package localruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveRootlessPodmanRegistryRotation(t *testing.T) {
	input := os.Getenv("CMP_TEST_PODMAN_PRIVATE_RESOURCE_PROFILE")
	if input == "" {
		t.Skip("requires a disposable rootless Podman profile and a private registry fixture")
	}
	cfg := collectorConfig{}
	profile, err := cfg.readResourceProfile(input, "podman")
	if err != nil {
		t.Fatal(err)
	}
	authority := registryAuthority(profile.Images["application"])
	accepted, err := readRegistryCredential(authority, profile.RegistryCredentials[authority])
	if err != nil {
		t.Fatal("the fixture needs a valid private registry binding for application")
	}
	work := t.TempDir()
	credentialPath := filepath.Join(work, "registry.json")
	rejected := accepted
	rejected.Password = rand.Text()
	writeEngineRegistryCredential(t, credentialPath, rejected)
	profile.RegistryCredentials = map[string]string{authority: credentialPath}
	raw, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(work, "profile.json")
	if err := os.WriteFile(profilePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	checkLiveRootlessPodman(t, ctx, ComposeProfile{Socket: profile.Socket, Runtime: "podman"})
	plan, err := PlanPodmanResource(ctx, profilePath, "pull-image", "application")
	if err != nil || !plan.valid() {
		t.Fatalf("plan did not establish that the pinned image is absent: %v", err)
	}
	profiles := []string{profilePath}
	now := time.Now()
	op := Operation{OperationInput: OperationInput{ID: "wrong-credential", Plan: plan}, WriteAuthorizedAt: &now}
	allow := func(context.Context) error { return nil }
	state, sent, err := cfg.runEngineResourceOperation(ctx, profiles, "podman", op, true, allow)
	if state != "" || !sent || err == nil {
		t.Fatalf("private registry accepted incorrect credentials: state=%q sent=%t err=%v", state, sent, err)
	}
	writeEngineRegistryCredential(t, credentialPath, accepted)
	op.ID = "withdrawn-credential"
	state, sent, err = cfg.runEngineResourceOperation(ctx, profiles, "podman", op, true, func(context.Context) error {
		return os.Remove(credentialPath)
	})
	if state != "" || sent || !errors.Is(err, errRegistryCredential) {
		t.Fatalf("pull used credentials withdrawn during authorization: state=%q sent=%t err=%v", state, sent, err)
	}
	writeEngineRegistryCredential(t, credentialPath, rejected)
	nextPath := filepath.Join(work, "registry.next")
	writeEngineRegistryCredential(t, nextPath, accepted)
	op.ID = "rotated-credential"
	state, sent, err = cfg.runEngineResourceOperation(ctx, profiles, "podman", op, true, func(context.Context) error {
		return os.Rename(nextPath, credentialPath)
	})
	if state != "present" || !sent || err != nil {
		t.Fatalf("pull did not use the credentials rotated during authorization: state=%q sent=%t err=%v", state, sent, err)
	}
	if err := os.Remove(credentialPath); err != nil {
		t.Fatal(err)
	}
	state, sent, err = cfg.runEngineResourceOperation(ctx, profiles, "podman", op, false, nil)
	if state != "present" || sent || err != nil {
		t.Fatalf("readback after credential removal: state=%q sent=%t err=%v", state, sent, err)
	}
	remove, err := PlanPodmanResource(ctx, profilePath, "remove-image", "application")
	if err != nil {
		t.Fatal(err)
	}
	op = Operation{OperationInput: OperationInput{ID: "evict-before-compose", Plan: remove}, WriteAuthorizedAt: &now}
	state, sent, err = cfg.runEngineResourceOperation(ctx, profiles, "podman", op, true, allow)
	if state != "absent" || !sent || err != nil {
		t.Fatalf("could not evict fixture image before Compose preparation: state=%q sent=%t err=%v", state, sent, err)
	}
	t.Run("Compose image preparation", func(t *testing.T) {
		testLiveRootlessComposeRegistryPull(t, ctx, profile, credentialPath, rejected, accepted)
	})
}

func testLiveRootlessComposeRegistryPull(t *testing.T, ctx context.Context, profile PodmanResourceProfile,
	credentialPath string, rejected, accepted registryCredential,
) {
	t.Helper()
	engine, err := profile.connect("podman")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.close()
	reference := profile.Images["application"]
	images := []composeCatalogImage{{Service: "web", Reference: reference}}
	raw, err := json.Marshal(map[string]any{"services": map[string]any{"web": map[string]string{"image": reference}}})
	if err != nil {
		t.Fatal(err)
	}
	manifest := composeCatalogManifest{
		Target:   composeCatalogTarget{Runtime: "podman", Action: "install", Project: "registry-rotation"},
		Resolved: ComposePlan{Services: []string{"web"}},
	}
	before, err := observeComposeCatalogDependencies(ctx, engine.client, manifest, raw)
	if err != nil || len(before.pending(images)) != 1 {
		t.Fatalf("Compose preparation needs one missing pinned image: %v", err)
	}
	entry := composeCatalogEntry{RegistryCredentials: profile.RegistryCredentials}
	writeEngineRegistryCredential(t, credentialPath, rejected)
	pulls, err := entry.prepareImagePulls(images, before.pending(images))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(credentialPath); err != nil {
		t.Fatal(err)
	}
	probe := ComposeProfile{Socket: profile.Socket, EngineID: profile.EngineID, Runtime: "podman"}
	allow := func(context.Context) error { return nil }
	if _, dispatched, err := runComposeCatalogImagePulls(ctx, probe, engine.client, manifest, raw, before, pulls, allow); dispatched || !errors.Is(err, errRegistryCredential) {
		t.Fatalf("Compose preparation accepted withdrawn credentials: %v", err)
	}
	nextPath := credentialPath + ".next"
	writeEngineRegistryCredential(t, nextPath, accepted)
	if err := os.Rename(nextPath, credentialPath); err != nil {
		t.Fatal(err)
	}
	after, dispatched, err := runComposeCatalogImagePulls(ctx, probe, engine.client, manifest, raw, before, pulls, allow)
	if err != nil || !dispatched || len(after.pending(images)) != 0 {
		t.Fatalf("Compose preparation did not use the rotated credentials: %v", err)
	}
}
