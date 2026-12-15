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

	"with-cloud-manager/app/delivery"
)

type composeCatalogState struct {
	configuration string
	version       string
	baseline      string
	instances     string
}

func prepareComposeCatalogExecution(ctx context.Context, cfg collectorConfig, profile ComposeProfile, client *http.Client, plan OperationPlan,
	approved composeCatalogManifest, raw []byte,
) (composeCatalogDependencies, []composePreparedPull, error) {
	targets, entries, catalogErr := composeCatalogEntries(ctx, cfg)
	authorized := approved.authorizationTarget()
	current, found := targets.matchApproval(authorized, approved.Resolved.EngineSHA256)
	if !found {
		return composeCatalogDependencies{}, nil, errors.Join(ErrConflict, catalogErr)
	}
	entry := entries[current.key()]
	state, err := readComposeCatalogState(ctx, client, approved.Resolved, approved.Target.LoopbackPort)
	if err != nil || state.baseline != plan.BaselineSHA256 || state.configuration != approved.CurrentConfigSHA ||
		state.instances != approved.InstancesSHA {
		return composeCatalogDependencies{}, nil, errors.Join(ErrConflict, err)
	}
	if approved.Diff != nil {
		diff, err := previewComposeDiff(ctx, cfg, approved.Resolved, profile, state, raw)
		if err != nil || approved.Diff.Baseline != diff.Baseline || approved.Diff.CurrentVersion != diff.CurrentVersion ||
			!slices.Equal(approved.Diff.Changes, diff.Changes) {
			return composeCatalogDependencies{}, nil, errors.Join(ErrConflict, err)
		}
		if approved.Edit != nil {
			if err := verifyComposeEditBaseline(cfg, entry, approved.Edit.Anchor, state, diff); err != nil {
				return composeCatalogDependencies{}, nil, err
			}
		}
	}
	images, volumes, err := composeCatalogResources(raw, approved.Resolved)
	if err != nil || !slices.Equal(images, approved.Images) {
		return composeCatalogDependencies{}, nil, errors.Join(ErrConflict, err)
	}
	dependencies, err := readComposeCatalogDependencies(ctx, client, profile.Runtime, plan.Action, plan.Target, images, volumes)
	pending := dependencies.pending(images)
	if err != nil || dependencies.fingerprint(images) != approved.DependenciesSHA ||
		!slices.Equal(dependencies.external, approved.ExternalVolumes) || !slices.Equal(pending, approved.PullImages) {
		return composeCatalogDependencies{}, nil, errors.Join(ErrConflict, err)
	}
	pulls, err := entry.prepareImagePulls(images, pending)
	return dependencies, pulls, errors.Join(catalogErr, err)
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
	instances := make([]composeInstanceIdentity, 0, len(containers))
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
		version := c.Labels[delivery.ComposeApplicationVersionLabel]
		if i == 0 && validLabel.MatchString(version) {
			state.version = version
		} else if version != state.version {
			state.version = ""
		}
		instances = append(instances, composeInstanceIdentity{c.ID, service})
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

type composeCatalogDependencies struct {
	imageIDs []string
	volumes  []string
	external []string
}

func (d composeCatalogDependencies) pending(images []composeCatalogImage) []string {
	var services []string
	for i, identity := range d.imageIDs {
		if identity == "" {
			services = append(services, images[i].Service)
		}
	}
	return services
}

func (d composeCatalogDependencies) fingerprint(images []composeCatalogImage) string {
	bindings := make([]string, 0, len(d.imageIDs)+len(d.volumes))
	for i, identity := range d.imageIDs {
		if identity == "" {
			identity = "absent"
		}
		bindings = append(bindings, "image\x00"+images[i].Service+"\x00"+identity)
	}
	bindings = append(bindings, d.volumes...)
	slices.Sort(bindings)
	return digest([]byte(strings.Join(bindings, "\x00")))
}

func (d composeCatalogDependencies) readyAfterPull(before composeCatalogDependencies) bool {
	if len(d.imageIDs) != len(before.imageIDs) || !slices.Equal(d.volumes, before.volumes) {
		return false
	}
	for i, identity := range d.imageIDs {
		if identity == "" || before.imageIDs[i] != "" && identity != before.imageIDs[i] {
			return false
		}
	}
	return true
}

func (d composeCatalogDependencies) same(other composeCatalogDependencies) bool {
	return slices.Equal(d.imageIDs, other.imageIDs) && slices.Equal(d.volumes, other.volumes) && slices.Equal(d.external, other.external)
}

func observeComposeCatalogDependencies(ctx context.Context, client *http.Client, manifest composeCatalogManifest, raw []byte) (composeCatalogDependencies, error) {
	images, volumes, err := composeCatalogResources(raw, manifest.Resolved)
	if err != nil {
		return composeCatalogDependencies{}, err
	}
	target := manifest.Target
	return readComposeCatalogDependencies(ctx, client, target.Runtime, target.Action, target.Project, images, volumes)
}

func readComposeCatalogDependencies(ctx context.Context, client *http.Client, runtime, action, project string, images []composeCatalogImage,
	volumes map[string]composeCatalogVolume,
) (composeCatalogDependencies, error) {
	state := composeCatalogDependencies{
		imageIDs: make([]string, 0, len(images)),
		volumes:  make([]string, 0, len(volumes)),
	}
	for _, image := range images {
		id, err := readComposeCatalogImage(ctx, client, image.Reference)
		if errors.Is(err, errDockerAbsent) && composeActionMayPull(action) {
			state.imageIDs = append(state.imageIDs, "")
			continue
		}
		if err != nil {
			return composeCatalogDependencies{}, errors.Join(ErrConflict, err)
		}
		state.imageIDs = append(state.imageIDs, id)
	}
	for logical, want := range volumes {
		if !validAssetID.MatchString(want.Name) || !validLabel.MatchString(logical) {
			return composeCatalogDependencies{}, ErrConflict
		}
		observed, err := readEngineVolume(ctx, client, runtime, want.Name)
		switch {
		case errors.Is(err, errDockerAbsent):
			if want.External || action == "start" || action == "stop" {
				return composeCatalogDependencies{}, fmt.Errorf("required Compose volume %s is absent: %w", logical, ErrConflict)
			}
			state.volumes = append(state.volumes, "volume\x00"+logical+"\x00absent")
			continue
		case err != nil:
			return composeCatalogDependencies{}, err
		}
		if observed.Name != want.Name || observed.CreatedAt.IsZero() ||
			!want.External && (action == "install" || observed.Labels[projectLabel] != project || observed.Labels[volumeLabel] != logical) {
			return composeCatalogDependencies{}, ErrConflict
		}
		if want.External {
			state.external = append(state.external, want.Name)
		}
		raw, err := json.Marshal(observed)
		if err != nil {
			return composeCatalogDependencies{}, err
		}
		state.volumes = append(state.volumes, "volume\x00"+logical+"\x00"+digest(raw))
	}
	slices.Sort(state.volumes)
	slices.Sort(state.external)
	return state, nil
}

func readComposeCatalogImage(ctx context.Context, client *http.Client, reference string) (string, error) {
	var result struct {
		ID          string `json:"Id"`
		Digest      string
		RepoDigests []string
	}
	path := "/images/" + url.PathEscape(reference) + "/json"
	if err := dockerGet(ctx, client, "http://docker", path, "", &result); err != nil {
		return "", err
	}
	_, pinned, ok := strings.Cut(reference, "@")
	hasDigest := slices.ContainsFunc(result.RepoDigests, func(ref string) bool { return strings.HasSuffix(ref, "@"+pinned) })
	if !ok || !validSHA(strings.TrimPrefix(result.ID, "sha256:")) || !hasDigest && result.Digest != pinned {
		return "", ErrConflict
	}
	return result.ID, nil
}
