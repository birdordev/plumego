package localruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLivePodmanVolumeReplacementFencesWrites(t *testing.T) {
	socket, image := os.Getenv("CMP_TEST_COMPOSE_CATALOG_SOCKET"), os.Getenv("CMP_TEST_COMPOSE_CATALOG_IMAGE")
	if socket == "" || image == "" {
		t.Skip("requires a disposable rootless Podman engine with a preloaded image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeClient)
	checkLiveRootlessPodman(t, ctx, ComposeProfile{Socket: socket, Runtime: "podman"})
	engine, err := runtimeIdentity(ctx, client, "podman")
	if err != nil {
		t.Fatal(err)
	}
	imageID, err := readComposeCatalogImage(ctx, client, image)
	if err != nil {
		t.Fatal(err)
	}
	name := "volume-identity-" + strings.ToLower(rand.Text())
	resource := resourceEngine{PodmanResourceProfile: PodmanResourceProfile{
		Name: name, Socket: socket, EngineID: engine, Volumes: map[string]string{"state": name},
	}, runtime: "podman", client: client}
	volumeTarget := resource.target("volume", "state")
	createVolume := func(call context.Context) error {
		labels := map[string]string{podmanOwnerLabel: name, podmanOperationLabel: "fixture-volume"}
		return resource.sendResource(call, http.MethodPost, "/volumes/create",
			map[string]any{"Name": name, "Driver": "local", "Labels": labels}, false, "")
	}
	removeVolume := func(call context.Context) error {
		return resource.sendResource(call, http.MethodDelete, "/volumes/"+url.PathEscape(name)+"?force=false", nil, false, "")
	}
	replaceVolume := func(call context.Context) error {
		if err := removeVolume(call); err != nil {
			return err
		}
		return createVolume(call)
	}
	if err := createVolume(ctx); err != nil {
		t.Fatal(err)
	}
	removed := false
	defer func() {
		if removed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := removeVolume(cleanup); err != nil {
			t.Error(err)
		}
	}()
	volumes := map[string]bool{name: true}
	before, err := readComposeUninstallVolumes(ctx, client, "podman", volumes, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	removal, err := resource.preflight(ctx, "remove-volume", "state")
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "remove", Plan: removal}}
	if state, sent, err := resource.executeResource(ctx, volumeTarget, op, false, true, replaceVolume); state != "" || sent ||
		!errors.Is(err, ErrConflict) || operationFailurePhases(err) != "readback" {
		t.Fatalf("replaced volume was still eligible for deletion: %q %t %v", state, sent, err)
	}
	retained, err := readComposeUninstallVolumes(ctx, client, "podman", volumes, before, true)
	if err != nil || retained[0] == before[0] {
		t.Fatalf("uninstall could not distinguish the replaced retained volume: %v", err)
	}
	lifecycle := containerLifecycle{ContainerLifecycleProfile: ContainerLifecycleProfile{
		Name: name, Version: "v1", Runtime: "podman", Socket: socket, EngineID: engine, ImageID: "sha256:" + strings.TrimPrefix(imageID, "sha256:"),
		Container: name, Command: []string{"/bin/true"}, Volumes: []ContainerVolumeMount{{Name: name, Destination: "/state"}},
	}, client: client, artifact: digest([]byte(name))}
	deps, current, err := lifecycle.preflight(ctx, "create")
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := deps.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := lifecycle.plan("create", baseline, current, "")
	if err != nil {
		t.Fatal(err)
	}
	summary, ok := plan.containerLifecycleSummary()
	if !ok {
		t.Fatal("invalid container creation plan")
	}
	op = Operation{OperationInput: OperationInput{ID: "create", Plan: plan}}
	if state, sent, evidence, err := lifecycle.executeLifecycle(ctx, op, summary, replaceVolume); state != "" || sent ||
		evidence != nil || !errors.Is(err, ErrConflict) || operationFailurePhases(err) != "preflight" {
		t.Fatalf("container creation was dispatched with a replaced volume: %q %t %v", state, sent, err)
	}
	observed, err := lifecycle.inspect(ctx, name, "none")
	if err != nil || observed.ID != "" {
		t.Fatalf("failed create changed the engine: %+v %v", observed, err)
	}
	allow := func(context.Context) error { return nil }
	containerPlan := func(action string) (Operation, containerLifecycleSummary) {
		t.Helper()
		deps, state, err := lifecycle.preflight(ctx, action)
		if err != nil {
			t.Fatal(err)
		}
		baseline, err := deps.fingerprint()
		if err != nil {
			t.Fatal(err)
		}
		plan, err := lifecycle.plan(action, baseline, state, "")
		if err != nil {
			t.Fatal(err)
		}
		summary, ok := plan.containerLifecycleSummary()
		if !ok {
			t.Fatal("invalid container plan")
		}
		return Operation{OperationInput: OperationInput{ID: action, Plan: plan}}, summary
	}
	op, summary = containerPlan("create")
	state, sent, evidence, err := lifecycle.executeLifecycle(ctx, op, summary, allow)
	if state != "created" || !sent || evidence == nil || err != nil {
		t.Fatalf("fresh container create: %q %t %v", state, sent, err)
	}
	id := evidence.ContainerID
	op, summary = containerPlan("retire")
	state, sent, evidence, err = lifecycle.executeLifecycle(ctx, op, summary, allow)
	if state != "retired" || !sent || evidence == nil || evidence.ContainerID != id || err != nil {
		t.Fatalf("fresh container retirement: %q %t %v", state, sent, err)
	}
	removal, err = resource.preflight(ctx, "remove-volume", "state")
	if err != nil {
		t.Fatal(err)
	}
	op = Operation{OperationInput: OperationInput{ID: "remove", Plan: removal}}
	if state, sent, err := resource.executeResource(ctx, volumeTarget, op, false, true, allow); state != "absent" || !sent || err != nil {
		t.Fatalf("fresh volume cleanup: %q %t %v", state, sent, err)
	}
	removed = true
}
