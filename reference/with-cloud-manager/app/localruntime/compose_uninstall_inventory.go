package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

type composeUninstallModel struct {
	Networks map[string]struct {
		Name     string
		External bool
	}
	Volumes map[string]struct{ Name string }
}

func readComposeUninstall(ctx context.Context, client *http.Client, plan ComposePlan, port int, raw []byte,
	previouslyRetained []composeUninstallObject, legacyReadback bool,
) (composeUninstallPlan, error) {
	var model composeUninstallModel
	if json.Unmarshal(raw, &model) != nil || len(model.Networks) > 8 || len(model.Volumes) > maxComposeRetainedVolumes {
		return composeUninstallPlan{}, ErrConflict
	}
	mounts := make(map[string]bool)
	for _, item := range previouslyRetained {
		mounts[item.Name] = true
	}
	for _, volume := range model.Volumes {
		if !validLabel.MatchString(volume.Name) {
			return composeUninstallPlan{}, ErrConflict
		}
		if _, exists := mounts[volume.Name]; !exists {
			mounts[volume.Name] = false
		}
	}
	containers, err := readComposeUninstallContainers(ctx, client, plan, port, mounts)
	if err != nil {
		return composeUninstallPlan{}, fmt.Errorf("verify stopped Compose services: %w", err)
	}
	networks, external, err := readComposeUninstallNetworks(ctx, client, plan.Project, model, containers)
	if err != nil {
		return composeUninstallPlan{}, fmt.Errorf("verify Compose networks: %w", err)
	}
	if len(mounts) > maxComposeRetainedVolumes {
		return composeUninstallPlan{}, ErrConflict
	}
	volumes, err := readComposeUninstallVolumes(ctx, client, plan.Runtime, mounts, previouslyRetained, legacyReadback)
	if err != nil {
		return composeUninstallPlan{}, fmt.Errorf("verify retained Compose volumes: %w", err)
	}
	return composeUninstallPlan{Containers: containers, Networks: networks, RetainedVolumes: volumes, ExternalNetworks: external}, nil
}

func readComposeUninstallContainers(ctx context.Context, client *http.Client, plan ComposePlan, port int, mounts map[string]bool,
) ([]composeUninstallObject, error) {
	containers, err := composeContainers(ctx, client, plan.Project)
	if err != nil || len(containers) > len(plan.Services) {
		return nil, errors.Join(ErrConflict, err)
	}
	result := make([]composeUninstallObject, 0, len(containers))
	for _, item := range containers {
		service := item.Labels[serviceLabel]
		if !slices.Contains(plan.Services, service) || item.Labels[projectLabel] != plan.Project ||
			item.Labels[composeVersionLabel] != plan.ConfigSHA256 || item.Labels[delivery.ComposeApplicationVersionLabel] != plan.Version ||
			strings.EqualFold(item.Labels["com.docker.compose.oneoff"], "true") ||
			(item.State != "exited" && item.State != "created") {
			return nil, ErrConflict
		}
		observed, err := inspectComposeContainer(ctx, client, item)
		if err != nil || observed.State.Running || observed.State.Status != item.State ||
			observed.Config.Labels[delivery.ComposeApplicationVersionLabel] != plan.Version {
			return nil, errors.Join(ErrConflict, err)
		}
		if service == "web" {
			if err := verifyComposeCatalogPort(ctx, client, item.ID, port); err != nil {
				return nil, err
			}
		}
		for _, mount := range observed.Mounts {
			if mount.Type == "volume" {
				if !validLabel.MatchString(mount.Name) {
					return nil, ErrConflict
				}
				mounts[mount.Name] = true
			}
		}
		result = append(result, composeUninstallObject{Name: service, ID: item.ID})
	}
	sortComposeUninstallObjects(result)
	if !validComposeUninstallObjects(result, len(plan.Services)) {
		return nil, ErrConflict
	}
	return result, nil
}

type composeNetworkObservation struct {
	composeReclaimResource
	Containers map[string]json.RawMessage
}

func readComposeUninstallNetworks(ctx context.Context, client *http.Client, project string, model composeUninstallModel,
	containers []composeUninstallObject,
) ([]composeUninstallObject, []composeUninstallObject, error) {
	owned := make(map[string]bool, len(containers))
	for _, item := range containers {
		owned[item.ID] = true
	}
	var remove, retained []composeUninstallObject
	names := make(map[string]string, len(model.Networks))
	for role, network := range model.Networks {
		if !validLabel.MatchString(role) || !validLabel.MatchString(network.Name) || names[network.Name] != "" {
			return nil, nil, ErrConflict
		}
		names[network.Name] = role
		var resource composeNetworkObservation
		err := dockerGet(ctx, client, "http://docker", "/networks/"+url.PathEscape(network.Name), "", &resource)
		if errors.Is(err, errDockerAbsent) && !network.External {
			continue
		}
		if err != nil || resource.Name != network.Name || !validSHA(resource.ID) {
			return nil, nil, errors.Join(ErrConflict, err)
		}
		if network.External {
			retained = append(retained, composeUninstallObject{resource.Name, resource.ID})
			continue
		}
		if resource.Labels[projectLabel] != project || resource.Labels[networkLabel] != role ||
			resource.Driver != "bridge" || resource.Scope != "local" {
			return nil, nil, ErrConflict
		}
		for id := range resource.Containers {
			if !owned[id] {
				return nil, nil, ErrConflict
			}
		}
		remove = append(remove, composeUninstallObject{resource.Name, resource.ID})
	}
	if err := verifyComposeUninstallNetworkInventory(ctx, client, project, remove, retained, owned); err != nil {
		return nil, nil, err
	}
	sortComposeUninstallObjects(remove)
	sortComposeUninstallObjects(retained)
	return remove, retained, nil
}

func verifyComposeUninstallNetworkInventory(ctx context.Context, client *http.Client, project string,
	remove, retained []composeUninstallObject, owned map[string]bool,
) error {
	body, err := json.Marshal(map[string][]string{"label": {projectLabel + "=" + project}})
	if err != nil {
		return err
	}
	query := url.Values{"filters": {string(body)}}.Encode()
	var networks []composeReclaimResource
	if err := dockerGet(ctx, client, "http://docker", "/networks", query, &networks); err != nil {
		return err
	}
	for _, network := range networks {
		name := composeUninstallObject{network.Name, network.ID}
		if network.Labels[projectLabel] != project || !slices.Contains(remove, name) && !slices.Contains(retained, name) {
			return ErrConflict
		}
	}
	if len(remove) == 0 {
		return nil
	}
	var attached []struct {
		ID string `json:"Id"`
		engineContainerReferences
	}
	if err := dockerGet(ctx, client, "http://docker", "/containers/json", "all=1", &attached); err != nil {
		return err
	}
	if attached == nil {
		return ErrConflict
	}
	for _, container := range attached {
		if owned[container.ID] {
			continue
		}
		for name, endpoint := range container.NetworkSettings.Networks {
			if slices.ContainsFunc(remove, func(n composeUninstallObject) bool { return n.Name == name || n.ID == endpoint.NetworkID }) {
				return ErrConflict
			}
		}
	}
	return nil
}

func readComposeUninstallVolumes(ctx context.Context, client *http.Client, runtime string, volumes map[string]bool,
	approved []composeUninstallObject, legacyReadback bool,
) ([]composeUninstallObject, error) {
	var retained []composeUninstallObject
	for _, name := range slices.Sorted(maps.Keys(volumes)) {
		volume, err := readEngineVolume(ctx, client, runtime, name)
		if errors.Is(err, errDockerAbsent) && !volumes[name] {
			continue
		}
		if err != nil || volume.Name != name || volume.Driver == "" || volume.CreatedAt.IsZero() {
			return nil, errors.Join(ErrConflict, err)
		}
		prefix := "compose-retained-volume-v1"
		if runtime == "podman" {
			prefix = "compose-retained-volume-podman-native"
			if legacyReadback {
				prior := composeUninstallObject{name, retainedVolumeDigest("compose-retained-volume-v1", volume, volume.CreatedAt.Truncate(time.Second))}
				if slices.Contains(approved, prior) {
					retained = append(retained, prior)
					continue
				}
			}
		}
		retained = append(retained, composeUninstallObject{name, retainedVolumeDigest(prefix, volume, volume.CreatedAt)})
	}
	return retained, nil
}

func retainedVolumeDigest(prefix string, volume volumeObservation, created time.Time) string {
	return digest([]byte(strings.Join([]string{prefix, volume.Name, volume.Driver, volume.Scope,
		created.UTC().Format(time.RFC3339Nano)}, "\x00")))
}

func sortComposeUninstallObjects(items []composeUninstallObject) {
	slices.SortFunc(items, func(left, right composeUninstallObject) int { return strings.Compare(left.Name, right.Name) })
}
