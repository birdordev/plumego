package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type composeCatalogState struct {
	configuration string
	baseline      string
	instances     string
}

func verifyComposeCatalogExecution(ctx context.Context, cfg collectorConfig, client *http.Client, plan OperationPlan,
	approved composeCatalogManifest, raw []byte,
) error {
	targets, _, catalogErr := composeCatalogEntries(ctx, cfg)
	if targets[approved.Target.key()] != approved.Target {
		return errors.Join(ErrConflict, catalogErr)
	}
	state, err := readComposeCatalogState(ctx, client, approved.Resolved, approved.Target.LoopbackPort)
	if err != nil || state.baseline != plan.BaselineSHA256 || state.configuration != approved.CurrentConfigSHA ||
		state.instances != approved.InstancesSHA {
		return errors.Join(ErrConflict, err)
	}
	images, volumes, err := composeCatalogResources(raw, approved.Resolved)
	if err != nil || !slices.Equal(images, approved.Images) {
		return errors.Join(ErrConflict, err)
	}
	binding, external, err := observeComposeCatalogDependencies(ctx, client, plan.Action, plan.Target, images, volumes)
	if err != nil || binding != approved.DependenciesSHA || !slices.Equal(external, approved.ExternalVolumes) {
		return errors.Join(ErrConflict, err)
	}
	return catalogErr
}

func readComposeCatalogState(ctx context.Context, client *http.Client, plan ComposePlan, port int) (composeCatalogState, error) {
	containers, err := composeContainers(ctx, client, plan.Project)
	if err != nil {
		return composeCatalogState{}, err
	}
	var state composeCatalogState
	if len(containers) != 0 && len(containers) != len(plan.Services) {
		return state, ErrConflict
	}
	type instance struct {
		ID, Service string
	}
	instances := make([]instance, 0, len(containers))
	status := make([]string, 0, len(containers))
	slices.SortFunc(containers, func(a, b composeContainer) int {
		return strings.Compare(a.Labels[serviceLabel], b.Labels[serviceLabel])
	})
	for i, c := range containers {
		service, configuration := c.Labels[serviceLabel], c.Labels[composeVersionLabel]
		if c.Labels[projectLabel] != plan.Project || service != plan.Services[i] || !validSHA(c.ID) ||
			strings.EqualFold(c.Labels["com.docker.compose.oneoff"], "true") || !validSHA(configuration) ||
			i > 0 && configuration != state.configuration {
			return state, ErrConflict
		}
		switch c.State {
		case "running", "exited", "created":
		default:
			return state, ErrConflict
		}
		if service == "web" {
			if err := verifyComposeCatalogPort(ctx, client, c.ID, port); err != nil {
				return state, err
			}
		}
		state.configuration = configuration
		instances = append(instances, instance{c.ID, service})
		status = append(status, c.State)
	}
	identities, err := json.Marshal(instances)
	if err != nil {
		return state, err
	}
	state.instances = digest(identities)
	state.baseline = digest([]byte(strings.Join(append([]string{state.configuration, state.instances}, status...), "\x00")))
	return state, nil
}

func verifyComposeCatalogPort(ctx context.Context, client *http.Client, id string, expected int) error {
	var response struct {
		ID         string `json:"Id"`
		HostConfig struct {
			PortBindings map[string][]struct{ HostIP, HostPort string }
		}
	}
	if err := dockerGet(ctx, client, "http://docker", "/containers/"+id+"/json", "", &response); err != nil {
		return err
	}
	if response.ID != id || len(response.HostConfig.PortBindings) != 1 {
		return ErrConflict
	}
	for _, bindings := range response.HostConfig.PortBindings {
		if len(bindings) != 1 || bindings[0].HostIP != "127.0.0.1" || bindings[0].HostPort != strconv.Itoa(expected) {
			return ErrConflict
		}
	}
	return nil
}

func composeCatalogResources(raw []byte, plan ComposePlan) ([]composeCatalogImage, map[string]composeCatalogVolume, error) {
	var resolved struct {
		Services map[string]struct{ Image string }
		Volumes  map[string]composeCatalogVolume
	}
	var model map[string]any
	if err := json.Unmarshal(raw, &model); err != nil || !portableComposeModel(model) {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	if err := json.Unmarshal(raw, &resolved); err != nil || len(resolved.Volumes) > 5 {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	images := make([]composeCatalogImage, 0, len(plan.Services))
	for _, service := range plan.Services {
		img := resolved.Services[service].Image
		images = append(images, composeCatalogImage{Service: service, Reference: img})
	}
	return images, resolved.Volumes, nil
}

type composeCatalogVolume struct {
	Name     string
	External bool
}

func observeComposeCatalogDependencies(ctx context.Context, client *http.Client, action, project string, images []composeCatalogImage,
	volumes map[string]composeCatalogVolume,
) (string, []string, error) {
	bindings := make([]string, 0, len(images)+len(volumes))
	for _, image := range images {
		var result struct {
			ID          string `json:"Id"`
			Digest      string
			RepoDigests []string
		}
		path := "/images/" + url.PathEscape(image.Reference) + "/json"
		if err := dockerGet(ctx, client, "http://docker", path, "", &result); err != nil {
			if errors.Is(err, errDockerAbsent) {
				return "", nil, fmt.Errorf("required image for %s is absent: %w", image.Service, ErrConflict)
			}
			return "", nil, err
		}
		_, pinned, ok := strings.Cut(image.Reference, "@")
		hasDigest := slices.ContainsFunc(result.RepoDigests, func(ref string) bool { return strings.HasSuffix(ref, "@"+pinned) })
		if !ok || !validSHA(strings.TrimPrefix(result.ID, "sha256:")) || !hasDigest && result.Digest != pinned {
			return "", nil, ErrConflict
		}
		bindings = append(bindings, "image\x00"+image.Service+"\x00"+result.ID)
	}
	external := make([]string, 0)
	for logical, want := range volumes {
		if !validAssetID.MatchString(want.Name) || !validLabel.MatchString(logical) {
			return "", nil, ErrConflict
		}
		var observed volumeObservation
		err := dockerGet(ctx, client, "http://docker", "/volumes/"+url.PathEscape(want.Name), "", &observed)
		switch {
		case errors.Is(err, errDockerAbsent):
			if want.External || action == "start" || action == "stop" {
				return "", nil, fmt.Errorf("required Compose volume %s is absent: %w", logical, ErrConflict)
			}
			bindings = append(bindings, "volume\x00"+logical+"\x00absent")
			continue
		case err != nil:
			return "", nil, err
		}
		if observed.Name != want.Name || observed.CreatedAt.IsZero() ||
			!want.External && (action == "install" || observed.Labels[projectLabel] != project || observed.Labels[volumeLabel] != logical) {
			return "", nil, ErrConflict
		}
		if want.External {
			external = append(external, want.Name)
		}
		raw, err := json.Marshal(observed)
		if err != nil {
			return "", nil, err
		}
		bindings = append(bindings, "volume\x00"+logical+"\x00"+digest(raw))
	}
	slices.Sort(bindings)
	slices.Sort(external)
	return digest([]byte(strings.Join(bindings, "\x00"))), external, nil
}
