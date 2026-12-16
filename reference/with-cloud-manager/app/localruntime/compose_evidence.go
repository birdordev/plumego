package localruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

type ComposeDeploymentEvidence struct {
	Configuration string                    `json:"configuration_sha256"`
	Services      []ComposeInstanceEvidence `json:"services"`
	Uninstall     *composeUninstallPlan     `json:"uninstall,omitempty"`
}

type ComposeInstanceEvidence struct {
	Service     string `json:"service"`
	ContainerID string `json:"container_id"`
	ImageID     string `json:"image_id"`
	State       string `json:"state"`
	Health      string `json:"health"`
}

type composeInstanceIdentity struct {
	ID, Service string
}

func composeExecutionEvidence(ctx context.Context, client *http.Client, approved composeCatalogManifest, stamp, state string, tuning *delivery.ComposeTuning) (*ComposeDeploymentEvidence, error) {
	if approved.Diff == nil {
		return nil, nil
	}
	return observeComposeEvidence(ctx, client, approved, stamp, state, tuning)
}

func observeComposeEvidence(ctx context.Context, client *http.Client, approved composeCatalogManifest, stamp, state string, tuning *delivery.ComposeTuning) (*ComposeDeploymentEvidence, error) {
	plan := approved.Resolved
	containers, err := composeContainers(ctx, client, plan.Project)
	if err != nil {
		return nil, err
	}
	if len(containers) != len(approved.Images) {
		return nil, ErrConflict
	}
	slices.SortFunc(containers, func(a, b composeContainer) int {
		return strings.Compare(a.Labels[serviceLabel], b.Labels[serviceLabel])
	})
	result := &ComposeDeploymentEvidence{Configuration: plan.ConfigSHA256, Services: make([]ComposeInstanceEvidence, 0, len(containers))}
	for i, container := range containers {
		expected := approved.Images[i]
		if container.Labels[projectLabel] != plan.Project || container.Labels[serviceLabel] != expected.Service ||
			container.Labels[composeVersionLabel] != plan.ConfigSHA256 ||
			stamp != "" && container.Labels[composeOperationLabel] != stamp ||
			strings.EqualFold(container.Labels["com.docker.compose.oneoff"], "true") {
			return nil, ErrConflict
		}
		inspected, err := inspectComposeContainer(ctx, client, container)
		if err != nil {
			return nil, err
		}
		image, err := readComposeCatalogImage(ctx, client, expected.Reference)
		if err != nil {
			return nil, err
		}
		imageID := strings.TrimPrefix(image, "sha256:")
		status := lifecycleControlStatus(inspected.State.Status)
		if strings.TrimPrefix(inspected.Image, "sha256:") != imageID || status != lifecycleControlStatus(container.State) ||
			inspected.State.Running != (status == "running") {
			return nil, ErrConflict
		}
		if tuning != nil && state != composeDeploymentFailed && !inspected.matchesTuning(composeServiceTuning(tuning, expected.Service)) {
			return nil, ErrConflict
		}
		result.Services = append(result.Services, ComposeInstanceEvidence{
			Service: expected.Service, ContainerID: inspected.ID, ImageID: imageID, State: status, Health: composeHealth(inspected),
		})
	}
	if !result.valid(approved, state) {
		return nil, ErrConflict
	}
	return result, nil
}

func composeServiceTuning(tuning *delivery.ComposeTuning, service string) delivery.ComposeServiceTuning {
	switch service {
	case "web":
		return tuning.Web
	case "database":
		return tuning.Database
	case "php":
		return tuning.PHP
	default:
		return delivery.ComposeServiceTuning{}
	}
}

func (c composeContainerInspection) matchesTuning(t delivery.ComposeServiceTuning) bool {
	host := c.HostConfig
	restart := host.RestartPolicy.Name
	if restart == "" {
		restart = "no"
	}
	limits := ContainerResourceLimits{CPUMillis: t.CPUMillis, MemoryMiB: t.MemoryMiB}
	return (t.Restart == "" || restart == t.Restart) && limits.matchesEngine(host.engineResourceLimits)
}

func composeHealth(inspected composeContainerInspection) string {
	if health := inspected.State.Health; health != nil && health.Status != "" && health.Status != "none" {
		switch health.Status {
		case "healthy", "unhealthy", "starting":
			return health.Status
		default:
			return "unknown"
		}
	}
	if inspected.Config.Healthcheck == nil || len(inspected.Config.Healthcheck.Test) == 0 || inspected.Config.Healthcheck.Test[0] == "NONE" {
		return "none"
	}
	return "unknown"
}

func (r *ComposeDeploymentEvidence) valid(approved composeCatalogManifest, state string) bool {
	if r == nil || r.Configuration != approved.Resolved.ConfigSHA256 {
		return false
	}
	if state == composeVersionMismatch && approved.ReadinessVersion == "" {
		return false
	}
	if approved.Uninstall != nil {
		return state == composeUninstalled && r.Services != nil && len(r.Services) == 0 && r.Uninstall != nil &&
			r.Uninstall.same(*approved.Uninstall)
	}
	if r.Uninstall != nil || len(r.Services) == 0 || len(r.Services) != len(approved.Images) {
		return false
	}
	identities := make([]composeInstanceIdentity, 0, len(r.Services))
	ids := make(map[string]bool, len(r.Services))
	failed := false
	for i, service := range r.Services {
		if service.Service != approved.Images[i].Service || !validSHA(service.ContainerID) || !validSHA(service.ImageID) || ids[service.ContainerID] {
			return false
		}
		ids[service.ContainerID] = true
		identities = append(identities, composeInstanceIdentity{service.ContainerID, service.Service})
		switch service.Health {
		case "none", "healthy", "unhealthy", "starting", "unknown":
		default:
			return false
		}
		switch state {
		case "running", composeVersionMismatch:
			if service.State != "running" || service.Health != "none" && service.Health != "healthy" {
				return false
			}
		case "stopped":
			if service.State != "exited" && service.State != "created" {
				return false
			}
		case composeDeploymentFailed:
			switch service.State {
			case "created", "exited", "dead":
				failed = true
			case "running":
				failed = failed || service.Health == "unhealthy"
			default:
				return false
			}
		default:
			return false
		}
	}
	if state == composeDeploymentFailed {
		return failed
	}
	if approved.Target.Action == "start" || approved.Target.Action == "stop" {
		raw, err := json.Marshal(identities)
		return err == nil && digest(raw) == approved.InstancesSHA
	}
	return true
}

func (p OperationPlan) acceptsComposeEvidence(receipt OperationReceipt) bool {
	needsReadback := receipt.Status == operationSucceeded ||
		receipt.Status == operationRejected && (receipt.State == composeDeploymentFailed || receipt.State == composeVersionMismatch)
	if p.Kind != "compose" || !p.composeCatalogBound() || !needsReadback {
		return receipt.Compose == nil
	}
	approved, valid := p.composeCatalogManifest()
	if !valid {
		return false
	}
	if receipt.State == composeVersionMismatch && (approved.ReadinessVersion == "" || approved.Diff == nil) {
		return false
	}
	if approved.Diff == nil && approved.Uninstall == nil {
		return receipt.Compose == nil
	}
	return receipt.Compose.valid(approved, receipt.State)
}
