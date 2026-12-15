package localruntime

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPodmanVolumeIdentityAndAuthorizedLegacyReadback(t *testing.T) {
	ctx := t.Context()
	const name = "site_state"
	image := "sha256:" + strings.Repeat("a", 64)
	created := "2026-12-15T00:00:00.001Z"
	client := &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Path {
		case "/v4.0.0/libpod/volumes/" + name + "/json":
			body = `{"Name":"site_state","Driver":"local","Scope":"local","CreatedAt":"` + created +
				`","Labels":{"io.plumego.podman.owner":"engine","io.plumego.podman.operation":"created-volume"}}`
		case "/images/" + image + "/json":
			body = `{"Id":"` + image + `"}`
		default:
			return nil, errors.New("unexpected engine request: " + req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	resource := resourceEngine{PodmanResourceProfile: PodmanResourceProfile{Name: "engine"}, runtime: "podman", client: client}
	target := engineResourceTarget{kind: "volume", name: name}
	lifecycle := containerLifecycle{ContainerLifecycleProfile: ContainerLifecycleProfile{
		Runtime: "podman", ImageID: image, Volumes: []ContainerVolumeMount{{Name: name, Destination: "/state"}},
	}, client: client}
	volumeScope := map[string]bool{name: true}
	beforeResource, err := resource.readResource(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	beforeLifecycle, err := lifecycle.dependencies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	beforeUninstall, err := readComposeUninstallVolumes(ctx, client, "podman", volumeScope, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	currentLifecycle, err := beforeLifecycle.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	seconds := beforeLifecycle.Volumes[0].CreatedAt.Truncate(time.Second)
	oldResource := digest([]byte(seconds.Format(time.RFC3339Nano) + "\x00created-volume"))
	oldLifecycle := lifecycleDependencies{ImageID: image, NetworkName: "none", Volumes: []lifecycleVolume{{name, seconds}}}
	oldLifecycleDigest, err := oldLifecycle.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	oldUninstall := []composeUninstallObject{{name, retainedVolumeDigest("compose-retained-volume-v1", volumeObservation{
		Name: name, Driver: "local", Scope: "local",
	}, seconds)}}
	if beforeResource.identity == oldResource || currentLifecycle == oldLifecycleDigest || beforeUninstall[0] == oldUninstall[0] {
		t.Fatal("new native dependency identities did not distinguish legacy approvals")
	}
	if matches, err := beforeLifecycle.matchesReadback(oldLifecycleDigest, true); err != nil || !matches {
		t.Fatalf("authorized historical lifecycle readback did not match: %v", err)
	}
	if matches, err := beforeLifecycle.matchesReadback(oldLifecycleDigest, false); err != nil || matches {
		t.Fatalf("legacy lifecycle fingerprint was accepted for new evidence: %v", err)
	}
	if retained, err := readComposeUninstallVolumes(ctx, client, "podman", volumeScope, oldUninstall, true); err != nil || retained[0] != oldUninstall[0] {
		t.Fatalf("authorized historical uninstall readback did not match: %v", err)
	}
	if retained, err := readComposeUninstallVolumes(ctx, client, "podman", volumeScope, oldUninstall, false); err != nil || retained[0] == oldUninstall[0] {
		t.Fatalf("legacy uninstall fingerprint was accepted for a new dispatch: %v", err)
	}

	created = "2026-12-15T00:00:00.002Z"
	if after, err := resource.readResource(ctx, target); err != nil || after.identity == beforeResource.identity {
		t.Fatalf("managed volume replacement was not distinguished: %v", err)
	}
	if after, err := lifecycle.dependencies(ctx); err != nil {
		t.Fatal(err)
	} else if matches, err := after.matchesReadback(currentLifecycle, true); err != nil || matches {
		t.Fatalf("native lifecycle evidence fell back after replacement: %v", err)
	}
	if retained, err := readComposeUninstallVolumes(ctx, client, "podman", volumeScope, beforeUninstall, true); err != nil || retained[0] == beforeUninstall[0] {
		t.Fatalf("native uninstall evidence fell back after replacement: %v", err)
	}
}
