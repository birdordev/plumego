package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type lifecycleDependencies struct {
	ImageID       string
	NetworkID     string
	NetworkName   string
	Volumes       []lifecycleVolume
	nativeVolumes bool
}

type lifecycleVolume struct {
	Name      string
	CreatedAt time.Time
}

func (d lifecycleDependencies) fingerprint() (string, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	if d.nativeVolumes {
		return digest(append([]byte("podman-native-volumes\x00"), raw...)), nil
	}
	return digest(raw), nil
}

func (d lifecycleDependencies) matchesReadback(expected string, legacy bool) (bool, error) {
	current, err := d.fingerprint()
	if err != nil || current == expected || !legacy || !d.nativeVolumes {
		return current == expected && err == nil, err
	}
	d.nativeVolumes = false
	d.Volumes = slices.Clone(d.Volumes)
	for i := range d.Volumes {
		d.Volumes[i].CreatedAt = d.Volumes[i].CreatedAt.Truncate(time.Second)
	}
	prior, err := d.fingerprint()
	return prior == expected && err == nil, err
}

type lifecycleContainerState struct {
	ID, Status, StartedAt, FinishedAt, Operation string
	PID                                          int
}

func (s lifecycleContainerState) stopped() bool {
	status := lifecycleControlStatus(s.Status)
	return status == "created" || status == "exited"
}

func (s lifecycleContainerState) baseline(dependencies string) string {
	return digest([]byte(strings.Join([]string{dependencies, s.ID, s.Status, s.StartedAt, s.FinishedAt}, "\x00")))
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
	result := lifecycleDependencies{ImageID: p.ImageID, NetworkName: "none", nativeVolumes: p.Runtime == "podman" && len(p.Volumes) != 0}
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
		volume, err := readEngineVolume(ctx, p.client, p.Runtime, mount.Name)
		if err != nil {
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
			Pid                               int
		}
		Config struct {
			Labels map[string]string
			Cmd    []string
		}
		HostConfig struct {
			Privileged, AutoRemove, PublishAllPorts bool
			NetworkMode                             string
			PortBindings                            map[string]json.RawMessage
			RestartPolicy                           engineRestartPolicy
			engineResourceLimits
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
		!p.RestartPolicy.matchesEngine(item.HostConfig.RestartPolicy) ||
		!p.Limits.matchesEngine(item.HostConfig.engineResourceLimits) ||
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
	state := lifecycleContainerState{item.ID, item.State.Status, item.State.StartedAt, item.State.FinishedAt, labels[lifecycleOperationLabel], item.State.Pid}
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
	if err := p.verifyEngine(ctx); err != nil {
		return lifecycleDependencies{}, lifecycleContainerState{}, err
	}
	if p.Runtime == "podman" && p.Limits != (ContainerResourceLimits{}) {
		switch action {
		case "create", "start", "restart", "resume":
			if err := p.verifyPodmanResourceControllers(ctx); err != nil {
				return lifecycleDependencies{}, lifecycleContainerState{}, err
			}
		}
	}
	deps, err := p.dependencies(ctx)
	if err != nil {
		return lifecycleDependencies{}, lifecycleContainerState{}, err
	}
	state, err := p.inspect(ctx, p.Container, deps.NetworkName)
	if err != nil {
		return lifecycleDependencies{}, lifecycleContainerState{}, err
	}
	if p.Runtime == "podman" && p.Limits != (ContainerResourceLimits{}) {
		switch action {
		case "start", "restart", "resume":
			if err := p.verifyPodmanCgroupMode(ctx, state.ID); err != nil {
				return lifecycleDependencies{}, lifecycleContainerState{}, err
			}
		}
	}
	if !state.allows(action) {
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
		NetworkMode   string
		SecurityOpt   []string
		Mounts        []mount
		RestartPolicy *engineRestartPolicy `json:",omitempty"`
		engineResourceLimits
	}
	input := struct {
		Image      string
		Cmd        []string `json:",omitempty"`
		Labels     map[string]string
		HostConfig hostConfig
	}{
		Image: p.ImageID, Cmd: p.Command,
		Labels:     map[string]string{lifecycleOwnerLabel: p.Name, lifecycleSpecLabel: p.artifact, lifecycleOperationLabel: operation},
		HostConfig: hostConfig{NetworkMode: network, SecurityOpt: []string{"no-new-privileges"}, RestartPolicy: p.RestartPolicy.enginePolicy(), engineResourceLimits: p.Limits.engineLimits()},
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
