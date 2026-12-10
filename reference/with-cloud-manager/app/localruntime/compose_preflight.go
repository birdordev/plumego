package localruntime

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"time"

	"with-cloud-manager/app/delivery"
)

type ComposeReadiness struct {
	Ready        bool     `json:"ready"`
	OS           string   `json:"os,omitempty"`
	Architecture string   `json:"architecture,omitempty"`
	Version      string   `json:"engine_version,omitempty"`
	FreeBytes    uint64   `json:"bundle_free_bytes,omitempty"`
	Problems     []string `json:"problems"`
}

var ErrComposePreflight = errors.New("compose preflight failed")

func CheckComposeTarget(ctx context.Context, target delivery.ComposeTarget, root string, minimum uint64) (ComposeReadiness, error) {
	result := ComposeReadiness{Problems: []string{}}
	if target.Validate() != nil || !cleanAbsolute(root) {
		return result, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	add := func(problem string) { result.Problems = append(result.Problems, problem) }
	if info, err := os.Lstat(root); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Mode().Perm()&0300 != 0300 {
		add("bundle_directory_unusable")
	} else if free, err := availableBytes(root); err != nil {
		add("bundle_space_unknown")
	} else {
		result.FreeBytes = free
		if free < minimum {
			add("bundle_space_insufficient")
		}
	}
	if err := exec.CommandContext(ctx, target.Binary, "version", "--short").Run(); err != nil {
		add("compose_unavailable")
	}
	probeEngine(ctx, target, &result, add)
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(target.Port)))
	if err != nil {
		add("loopback_port_unavailable")
	} else if err := listener.Close(); err != nil {
		add("loopback_port_unavailable")
	}
	result.Ready = len(result.Problems) == 0
	if !result.Ready {
		return result, ErrComposePreflight
	}
	return result, nil
}

func probeEngine(ctx context.Context, target delivery.ComposeTarget, result *ComposeReadiness, add func(string)) {
	client, closeClient, err := localDockerClient(target.Socket)
	if err != nil {
		add("engine_unreachable")
		return
	}
	defer closeClient()
	var info struct{ ID, OSType, Architecture, ServerVersion string }
	if err := dockerGet(ctx, client, "http://docker", "/info", "", &info); err != nil {
		add("engine_unreachable")
		return
	}
	engine := ComposeProfile{Runtime: target.Runtime, EngineID: target.EngineID}
	if target.Runtime == "podman" && !engine.matchesEngine(ctx, client) || target.Runtime != "podman" && info.ID != target.EngineID {
		add("engine_identity_changed")
		return
	}
	result.OS, result.Architecture, result.Version = info.OSType, info.Architecture, info.ServerVersion
	if result.OS != "linux" || result.Architecture == "" {
		add("engine_platform_unsupported")
	}
	var containers []struct {
		Ports []struct {
			PublicPort int
			Type       string
		}
	}
	if err := dockerGet(ctx, client, "http://docker", "/containers/json", "", &containers); err != nil {
		add("engine_ports_unknown")
		return
	}
	for _, container := range containers {
		for _, port := range container.Ports {
			if port.PublicPort == target.Port && port.Type == "tcp" {
				add("engine_port_in_use")
				return
			}
		}
	}
	if !engine.matchesEngine(ctx, client) {
		add("engine_identity_changed")
	}
}
