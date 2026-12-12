package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type lifecycleDependencies struct {
	ImageID     string
	NetworkID   string
	NetworkName string
	Volumes     []lifecycleVolume
}

type lifecycleVolume struct {
	Name      string
	CreatedAt time.Time
}

func (d lifecycleDependencies) fingerprint() string {
	raw, _ := json.Marshal(d)
	return digest(raw)
}

type lifecycleContainerState struct {
	ID, Status, StartedAt, FinishedAt, Operation string
}

func (s lifecycleContainerState) stopped() bool {
	return s.Status == "created" || s.Status == "configured" || s.Status == "exited" || s.Status == "stopped"
}

func (p containerLifecycle) dependencies(ctx context.Context) (lifecycleDependencies, error) {
	var image struct {
		ID     string `json:"Id"`
		Config struct{ Volumes map[string]json.RawMessage }
	}
	if err := dockerGet(ctx, p.client, "http://docker", "/images/"+url.PathEscape(p.ImageID)+"/json", "", &image); err != nil {
		return lifecycleDependencies{}, err
	}
	if !sameLifecycleImage(image.ID, p.ImageID) {
		return lifecycleDependencies{}, ErrConflict
	}
	for destination := range image.Config.Volumes {
		if !slices.ContainsFunc(p.Volumes, func(m ContainerVolumeMount) bool { return m.Destination == destination }) {
			return lifecycleDependencies{}, ErrConflict
		}
	}
	result := lifecycleDependencies{ImageID: p.ImageID, NetworkName: "none"}
	if p.NetworkID != "" {
		var network struct {
			ID                  string `json:"Id"`
			Name, Driver, Scope string
		}
		if err := dockerGet(ctx, p.client, "http://docker", "/networks/"+p.NetworkID, "", &network); err != nil {
			return lifecycleDependencies{}, err
		}
		if network.ID != p.NetworkID || !validLabel.MatchString(network.Name) || network.Driver != "bridge" || network.Scope != "local" {
			return lifecycleDependencies{}, ErrConflict
		}
		result.NetworkID, result.NetworkName = network.ID, network.Name
	}
	for _, mount := range p.Volumes {
		var volume volumeObservation
		if err := dockerGet(ctx, p.client, "http://docker", "/volumes/"+url.PathEscape(mount.Name), "", &volume); err != nil {
			return lifecycleDependencies{}, err
		}
		if volume.Name != mount.Name || volume.CreatedAt.IsZero() || volume.Scope != "local" || volume.Driver != "local" || len(volume.Options) != 0 {
			return lifecycleDependencies{}, ErrConflict
		}
		result.Volumes = append(result.Volumes, lifecycleVolume{volume.Name, volume.CreatedAt.UTC()})
	}
	return result, nil
}

func sameLifecycleImage(observed, pinned string) bool {
	return observed == pinned || "sha256:"+observed == pinned
}

func (p containerLifecycle) inspect(ctx context.Context, selector, network string) (lifecycleContainerState, error) {
	var item struct {
		ID, Name, Image string
		State           struct {
			Status, StartedAt, FinishedAt     string
			Running, Paused, Restarting, Dead bool
		}
		Config struct {
			Labels map[string]string
			Cmd    []string
		}
		HostConfig struct {
			Privileged, AutoRemove, PublishAllPorts bool
			NetworkMode                             string
			PortBindings                            map[string]json.RawMessage
		}
		NetworkSettings struct {
			Networks map[string]lifecycleNetworkEndpoint
		}
		Mounts []struct {
			Type, Name, Destination string
			RW                      bool
		}
	}
	err := dockerGet(ctx, p.client, "http://docker", "/containers/"+url.PathEscape(selector)+"/json", "", &item)
	if errors.Is(err, errDockerAbsent) {
		return lifecycleContainerState{}, nil
	}
	if err != nil {
		return lifecycleContainerState{}, err
	}
	labels := item.Config.Labels
	if !validSHA(item.ID) || selector != p.Container && item.ID != selector || strings.TrimPrefix(item.Name, "/") != p.Container ||
		!sameLifecycleImage(item.Image, p.ImageID) || labels[lifecycleOwnerLabel] != p.Name || labels[lifecycleSpecLabel] != p.artifact ||
		!validLabel.MatchString(labels[lifecycleOperationLabel]) || item.HostConfig.Privileged || item.HostConfig.AutoRemove ||
		item.HostConfig.PublishAllPorts || len(item.HostConfig.PortBindings) != 0 ||
		!p.matchesNetworks(item.HostConfig.NetworkMode, network, item.NetworkSettings.Networks) ||
		len(p.Command) != 0 && !slices.Equal(item.Config.Cmd, p.Command) || len(item.Mounts) != len(p.Volumes) {
		return lifecycleContainerState{}, ErrConflict
	}
	seen := make(map[string]bool, len(item.Mounts))
	for _, mount := range item.Mounts {
		if mount.Type != "volume" || seen[mount.Destination] || !slices.Contains(p.Volumes, ContainerVolumeMount{
			Name: mount.Name, Destination: mount.Destination, ReadOnly: !mount.RW,
		}) {
			return lifecycleContainerState{}, ErrConflict
		}
		seen[mount.Destination] = true
	}
	state := lifecycleContainerState{item.ID, item.State.Status, item.State.StartedAt, item.State.FinishedAt, labels[lifecycleOperationLabel]}
	if state.stopped() && (item.State.Running || item.State.Paused || item.State.Restarting || item.State.Dead) {
		return lifecycleContainerState{}, ErrConflict
	}
	return state, nil
}

type lifecycleNetworkEndpoint struct {
	NetworkID string
}

func (p containerLifecycle) matchesNetworks(mode, name string, networks map[string]lifecycleNetworkEndpoint) bool {
	endpoint, found := networks[name]
	if len(networks) > 1 || len(networks) == 1 && !found {
		return false
	}
	if p.NetworkID == "" {
		return mode == "none"
	}
	if endpoint.NetworkID != "" && endpoint.NetworkID != p.NetworkID {
		return false
	}
	if mode == name || mode == p.NetworkID {
		return true
	}
	// Podman 兼容接口以 bridge 表示自定义网络，附着记录仍携带具体网络 ID。
	return p.Runtime == "podman" && mode == "bridge" && endpoint.NetworkID == p.NetworkID
}

func (p containerLifecycle) preflight(ctx context.Context, action string) (lifecycleDependencies, lifecycleContainerState, error) {
	if !p.checkEngine(ctx) {
		return lifecycleDependencies{}, lifecycleContainerState{}, errObservation
	}
	deps, err := p.dependencies(ctx)
	if err != nil {
		return lifecycleDependencies{}, lifecycleContainerState{}, err
	}
	state, err := p.inspect(ctx, p.Container, deps.NetworkName)
	if err != nil {
		return lifecycleDependencies{}, lifecycleContainerState{}, err
	}
	if action == "create" && state.ID != "" || action == "retire" && (state.ID == "" || !state.stopped()) {
		return lifecycleDependencies{}, lifecycleContainerState{}, ErrConflict
	}
	return deps, state, nil
}

func (p containerLifecycle) createRequest(ctx context.Context, operation, network string) (*http.Request, error) {
	type volumeOptions struct{ NoCopy bool }
	type mount struct {
		Type, Source, Target string
		ReadOnly             bool
		VolumeOptions        volumeOptions
	}
	type hostConfig struct {
		NetworkMode string
		SecurityOpt []string
		Mounts      []mount
	}
	input := struct {
		Image      string
		Cmd        []string `json:",omitempty"`
		Labels     map[string]string
		HostConfig hostConfig
	}{
		Image: p.ImageID, Cmd: p.Command,
		Labels:     map[string]string{lifecycleOwnerLabel: p.Name, lifecycleSpecLabel: p.artifact, lifecycleOperationLabel: operation},
		HostConfig: hostConfig{NetworkMode: network, SecurityOpt: []string{"no-new-privileges"}},
	}
	for _, volume := range p.Volumes {
		input.HostConfig.Mounts = append(input.HostConfig.Mounts, mount{"volume", volume.Name, volume.Destination, volume.ReadOnly, volumeOptions{true}})
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/containers/create?"+
		url.Values{"name": {p.Container}}.Encode(), bytes.NewReader(raw))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, err
}

func dispatchContainerLifecycleRequest(client *http.Client, req *http.Request) {
	if response, err := client.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}
}
