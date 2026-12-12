package localruntime

import (
	"maps"
	"slices"
	"time"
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

type PodmanPreflightState struct {
	ID        string         `json:"id"`
	Status    string         `json:"status"`
	ExpiresAt time.Time      `json:"expires_at"`
	Plan      *OperationPlan `json:"plan,omitempty"`
}

type podmanPreflightClaim struct {
	Work  *PodmanPreflightInput `json:"work,omitempty"`
	Lease string                `json:"lease,omitempty"`
}

type podmanPreflightReceipt struct {
	Plan   *OperationPlan `json:"plan,omitempty"`
	Lease  string         `json:"lease"`
	Status string         `json:"status"`
}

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
	kind, _ := podmanAction(i.Action)
	return workspaceJobID.MatchString(i.ID) && validPodmanProfileName(i.Profile) && validSHA(i.Generation) &&
		kind != "" && validLabel.MatchString(i.Resource)
}

func (i PodmanPreflightInput) matches(targets PodmanTargets) bool {
	p := targets[i.Profile]
	if p.Generation != i.Generation {
		return false
	}
	kind, _ := podmanAction(i.Action)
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

func (r podmanPreflightReceipt) valid() bool {
	if !validPodmanPreflightLease(r.Lease) {
		return false
	}
	switch r.Status {
	case "ready":
		return r.Plan != nil && r.Plan.Kind == podmanResourceKind && r.Plan.valid()
	case "ineligible", "unavailable":
		return r.Plan == nil
	default:
		return false
	}
}

func validPodmanPreflightLease(lease string) bool {
	return len(lease) >= 24 && validLabel.MatchString(lease)
}
