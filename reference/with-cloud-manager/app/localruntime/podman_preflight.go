package localruntime

import (
	"maps"
	"slices"
)

const PodmanPreflightMigration = "0406_local_podman_preflights"

type PodmanTargets map[string]PodmanTargetProfile

type PodmanTargetProfile struct {
	Generation string   `json:"generation"`
	Images     []string `json:"images,omitempty"`
	Networks   []string `json:"networks,omitempty"`
	Volumes    []string `json:"volumes,omitempty"`
}

type PodmanPreflightInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
	Action     string `json:"action"`
	Resource   string `json:"resource"`
}

type PodmanPreflightState ConnectorPreflightState

func podmanPreflights() connectorPreflights[PodmanTargets, PodmanPreflightInput] {
	return connectorPreflights[PodmanTargets, PodmanPreflightInput]{
		table: "cmp_local_podman_preflights", catalog: "podman_targets", events: "local_podman_preflight_",
	}
}

func (i PodmanPreflightInput) preflightID() string { return i.ID }
func (targets PodmanTargets) empty() bool          { return len(targets) == 0 }

func (p PodmanResourceProfile) preflightTargets() (PodmanTargetProfile, error) {
	generation, err := p.generation()
	if err != nil {
		return PodmanTargetProfile{}, err
	}
	return PodmanTargetProfile{Generation: generation, Images: slices.Sorted(maps.Keys(p.Images)),
		Networks: slices.Sorted(maps.Keys(p.Networks)), Volumes: slices.Sorted(maps.Keys(p.Volumes))}, nil
}

func (targets PodmanTargets) valid() bool {
	if targets == nil || len(targets) > 8 {
		return false
	}
	for name, p := range targets {
		total := len(p.Images) + len(p.Networks) + len(p.Volumes)
		if !validPodmanProfileName(name) || !validSHA(p.Generation) || total < 1 || total > 32 {
			return false
		}
		for _, values := range [][]string{p.Images, p.Networks, p.Volumes} {
			for i, key := range values {
				if !validLabel.MatchString(key) || i > 0 && values[i-1] >= key {
					return false
				}
			}
		}
	}
	return true
}

func validPodmanProfileName(name string) bool {
	return len(name) <= 64 && validLabel.MatchString(name)
}

func (i PodmanPreflightInput) valid() bool {
	kind, _ := engineResourceAction(i.Action)
	return workspaceJobID.MatchString(i.ID) && validPodmanProfileName(i.Profile) && validSHA(i.Generation) &&
		kind != "" && validLabel.MatchString(i.Resource)
}

func (i PodmanPreflightInput) matches(targets PodmanTargets) bool {
	p := targets[i.Profile]
	if p.Generation != i.Generation {
		return false
	}
	kind, _ := engineResourceAction(i.Action)
	switch kind {
	case "image":
		return slices.Contains(p.Images, i.Resource)
	case "network":
		return slices.Contains(p.Networks, i.Resource)
	case "volume":
		return slices.Contains(p.Volumes, i.Resource)
	default:
		return false
	}
}

func (i PodmanPreflightInput) matchesPlan(p OperationPlan) bool {
	return p.Kind == podmanResourceKind && p.Target == i.Profile && p.ArtifactSHA256 == i.Generation &&
		p.Action == i.Action && p.Resource == i.Resource && p.valid()
}

func (i PodmanPreflightInput) matchesCatalogPlan(targets PodmanTargets, _ OperationPlan) bool {
	return i.matches(targets)
}
