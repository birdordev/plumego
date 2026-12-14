package localruntime

import (
	"cmp"
	"context"
	"errors"
)

const registryProfileKind = "container-registry"
const maxRegistryConsumers = maxComposeCatalogBundles + 16

type RegistryObservation struct {
	Authority string             `json:"authority"`
	Consumers []RegistryConsumer `json:"consumers,omitempty"`
}

type RegistryConsumer struct {
	Runtime string `json:"runtime"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

func compareRegistryConsumer(a, b RegistryConsumer) int {
	return cmp.Or(cmp.Compare(a.Runtime, b.Runtime), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version))
}

func validRegistryObservation(item Resource) bool {
	r := item.Registry
	if r == nil || !validPodmanProfileName(item.Name) || item.ID != registryProfileKind+":"+item.Name ||
		item.Parent != "" || item.Runtime != "" || item.CPU != 0 || item.CPUMilli != 0 || item.MemoryBytes != 0 || item.DiskBytes != 0 ||
		item.State != "running" && item.State != "degraded" ||
		r.Authority == "" || registryAuthority(r.Authority+"/image") != r.Authority || len(r.Consumers) > maxRegistryConsumers {
		return false
	}
	for i, user := range r.Consumers {
		if user.Runtime != "docker" && user.Runtime != "podman" || !validLabel.MatchString(user.Name) ||
			user.Kind != "compose" && user.Kind != "engine" ||
			user.Kind == "compose" && !validLabel.MatchString(user.Version) || user.Kind == "engine" && user.Version != "" ||
			i != 0 && compareRegistryConsumer(r.Consumers[i-1], user) >= 0 {
			return false
		}
	}
	return true
}

func (cfg collectorConfig) collectRegistryProfiles(ctx context.Context, binds map[string][]RegistryConsumer) ([]Resource, error) {
	if len(cfg.RegistryProfiles) == 0 {
		return nil, nil
	}
	var observedErr error
	for _, entry := range cfg.ComposeCatalog {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(observedErr, err)
		}
		if len(entry.RegistryRefs) == 0 {
			continue
		}
		bundle, p, err := describeComposeCatalogBundle(cfg, entry.Bundle)
		if err == nil {
			_, err = cfg.bindComposeRegistries(entry, bundle.Application)
		}
		if err != nil {
			observedErr = errors.Join(observedErr, err)
			continue
		}
		noteRegistryConsumers(binds, entry.RegistryRefs, RegistryConsumer{
			Runtime: normalizedComposeRuntime(p.Runtime), Kind: "compose", Name: p.Project, Version: p.Version,
		})
	}
	return cfg.RegistryProfiles.observation(binds), observedErr
}

func noteRegistryConsumers(binds map[string][]RegistryConsumer, refs []string, user RegistryConsumer) {
	for _, name := range refs {
		binds[name] = append(binds[name], user)
	}
}
