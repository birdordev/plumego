package localruntime

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

func collectPodmanCompose(ctx context.Context, source podmanComposeSource) ([]Resource, error) {
	client, closeClient, err := localDockerClient(source.Socket)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	return readPodmanCompose(ctx, client, source)
}

func readPodmanCompose(ctx context.Context, client *http.Client, source podmanComposeSource) ([]Resource, error) {
	verify := func() error {
		actual, err := runtimeIdentity(ctx, client, "podman")
		if err != nil || actual != source.EngineID {
			return errors.Join(errObservation, err)
		}
		return nil
	}
	if err := verify(); err != nil {
		return nil, err
	}
	containers, networks, volumes, err := listComposeInventory(ctx, client, "http://docker")
	if err != nil {
		return nil, err
	}
	if err := verify(); err != nil {
		return nil, err
	}
	engine := Resource{ID: "podman-engine:compose:" + source.EngineID, Kind: "podman-engine",
		Name: "podman-" + source.EngineID[:12], State: "running", Runtime: "podman"}
	items, err := projectCompose(engine, source.EngineID, source.Projects, containers, networks, volumes, func(kind string, names ...string) string {
		return kind + ":podman-compose:" + digest([]byte(source.EngineID+"\x00"+strings.Join(names, "\x00")))
	})
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Runtime = "podman"
	}
	return items, nil
}
