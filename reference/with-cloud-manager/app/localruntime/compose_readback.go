package localruntime

import (
	"context"
	"net/http"
	"strings"
)

const composeDeploymentFailed = "compose_deployment_failed"

type composeContainerInspection struct {
	ID    string `json:"Id"`
	Image string
	State struct {
		Status  string
		Running bool
		Health  *struct{ Status string }
	}
	Config struct {
		Labels      map[string]string
		Healthcheck *struct{ Test []string }
	}
	Mounts     []struct{ Type, Name string }
	HostConfig struct {
		NanoCpus      int64
		CpuQuota      int64
		CpuPeriod     int64
		Memory        int64
		RestartPolicy struct{ Name string }
	}
}

func inspectComposeContainer(ctx context.Context, client *http.Client, container composeContainer) (composeContainerInspection, error) {
	var observed composeContainerInspection
	if !validSHA(container.ID) {
		return observed, ErrConflict
	}
	if err := dockerGet(ctx, client, "http://docker", "/containers/"+container.ID+"/json", "", &observed); err != nil {
		return observed, err
	}
	if observed.ID != container.ID {
		return observed, ErrConflict
	}
	for _, label := range []string{projectLabel, serviceLabel, composeVersionLabel, composeOperationLabel} {
		if observed.Config.Labels[label] != container.Labels[label] {
			return observed, ErrConflict
		}
	}
	return observed, nil
}

func (c composeContainerInspection) ready() bool {
	if !c.State.Running {
		return false
	}
	configured := c.Config.Healthcheck != nil && len(c.Config.Healthcheck.Test) > 0 && c.Config.Healthcheck.Test[0] != "NONE"
	if health := c.State.Health; health != nil && health.Status != "" && health.Status != "none" {
		return health.Status == "healthy"
	}
	return !configured
}

func observeFailedComposeDeployment(ctx context.Context, client *http.Client, plan ComposePlan, stamp string) (bool, error) {
	containers, err := composeContainers(ctx, client, plan.Project)
	if err != nil || stamp == "" || len(containers) != len(plan.Services) || len(containers) == 0 {
		return false, err
	}
	seen := make(map[string]bool, len(containers))
	failed := false
	for _, container := range containers {
		labels := container.Labels
		service := labels[serviceLabel]
		if labels[projectLabel] != plan.Project || labels[composeVersionLabel] != plan.ConfigSHA256 ||
			labels[composeOperationLabel] != stamp || strings.EqualFold(labels["com.docker.compose.oneoff"], "true") ||
			seen[service] || !hasName(plan.Services, service) {
			return false, nil
		}
		observed, err := inspectComposeContainer(ctx, client, container)
		if err != nil {
			return false, err
		}
		seen[service] = true
		status := lifecycleControlStatus(observed.State.Status)
		if status != lifecycleControlStatus(container.State) {
			return false, nil
		}
		switch status {
		case "created", "exited", "dead":
			if observed.State.Running {
				return false, ErrConflict
			}
			failed = true
		case "running":
			if !observed.State.Running {
				return false, ErrConflict
			}
			failed = failed || observed.State.Health != nil && observed.State.Health.Status == "unhealthy"
		default:
			return false, nil
		}
	}
	return failed, nil
}
