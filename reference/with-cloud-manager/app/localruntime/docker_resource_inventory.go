package localruntime

import "context"

func appendDockerResourceInventory(ctx context.Context, items []Resource, profile string, source *dockerSource) ([]Resource, error) {
	engine, err := openResourceEngine(profile, "docker")
	if err != nil {
		return nil, err
	}
	defer engine.close()
	observed := engine.inventory(ctx)
	for i := range items {
		if items[i].ID != observed[0].ID {
			continue
		}
		if source == nil || source.Name != engine.Name || source.EngineID != engine.EngineID {
			return nil, ErrConflict
		}
		if observed[0].State == "degraded" {
			items[i].State = "degraded"
		}
		return append(items, observed[1:]...), nil
	}
	return append(items, observed...), nil
}
