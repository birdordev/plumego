package localruntime

import "context"

func (cfg collectorConfig) collectEngineInventory(ctx context.Context, items []Resource, binds map[string][]RegistryConsumer) ([]Resource, error) {
	for _, source := range []struct {
		runtime string
		files   []string
	}{{"docker", cfg.DockerResources}, {"podman", cfg.PodmanResources}} {
		for _, file := range source.files {
			engine, err := cfg.openResourceEngine(file, source.runtime)
			if err != nil {
				return nil, err
			}
			observed := engine.inventory(ctx)
			engine.close()
			noteRegistryConsumers(binds, engine.RegistryRefs, RegistryConsumer{Runtime: source.runtime, Kind: "engine", Name: engine.Name})
			if source.runtime == "docker" {
				items, err = mergeDockerResourceInventory(items, observed, cfg.Docker, engine.PodmanResourceProfile)
				if err != nil {
					return nil, err
				}
			} else {
				items = append(items, observed...)
			}
		}
	}
	return items, nil
}

func mergeDockerResourceInventory(items, observed []Resource, source *dockerSource, profile PodmanResourceProfile) ([]Resource, error) {
	for i := range items {
		if items[i].ID != observed[0].ID {
			continue
		}
		if source == nil || source.Name != profile.Name || source.EngineID != profile.EngineID {
			return nil, ErrConflict
		}
		if observed[0].State == "degraded" {
			items[i].State = "degraded"
		}
		return append(items, observed[1:]...), nil
	}
	return append(items, observed...), nil
}
