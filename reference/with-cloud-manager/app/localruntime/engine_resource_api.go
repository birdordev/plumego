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

func (p resourceEngine) observe(ctx context.Context, target engineResourceTarget) (engineResourceState, error) {
	state, err := p.readResource(ctx, target)
	if err != nil || state.identity == "" || state.attached {
		return state, err
	}
	state.attached, err = p.resourceAttached(ctx, target, state.identity)
	return state, err
}

func (p resourceEngine) readResource(ctx context.Context, target engineResourceTarget) (engineResourceState, error) {
	var state engineResourceState
	ownerLabel, operationLabel := p.resourceLabels()
	switch target.kind {
	case "image":
		var response struct {
			ID          string `json:"Id"`
			Digest      string
			RepoDigests []string
			RepoTags    []string
			Size        int64
		}
		if err := p.getResource(ctx, target, &response); err != nil {
			return state, engineResourceMissing(err)
		}
		sum := strings.TrimPrefix(response.ID, "sha256:")
		_, pinned, _ := strings.Cut(target.name, "@")
		exact := slices.Contains(response.RepoDigests, target.name) || p.runtime == "podman" && response.Digest == pinned
		shared := len(response.RepoTags) != 0
		if p.runtime == "docker" {
			expected := canonicalDockerDigest(target.name)
			exact = slices.ContainsFunc(response.RepoDigests, func(reference string) bool {
				return canonicalDockerDigest(reference) == expected
			})
			otherReference := func(reference string) bool { return canonicalDockerDigest(reference) != expected }
			shared = slices.ContainsFunc(response.RepoTags, otherReference) ||
				slices.ContainsFunc(response.RepoDigests, otherReference)
		}
		if !validSHA(sum) || response.Size < 0 || !exact {
			return state, ErrConflict
		}
		return engineResourceState{identity: sum, size: response.Size, attached: shared}, nil
	case "network":
		var response struct {
			ID         string `json:"Id"`
			Name       string
			Driver     string
			Scope      string
			Internal   bool
			Labels     map[string]string
			Containers map[string]json.RawMessage
		}
		if err := p.getResource(ctx, target, &response); err != nil {
			return state, engineResourceMissing(err)
		}
		if !validSHA(response.ID) || response.Name != target.name || response.Driver != "bridge" ||
			response.Scope != "local" || response.Internal != target.internal || response.Labels[ownerLabel] != p.Name ||
			!validLabel.MatchString(response.Labels[operationLabel]) {
			return state, ErrConflict
		}
		return engineResourceState{identity: response.ID, operation: response.Labels[operationLabel],
			attached: len(response.Containers) != 0}, nil
	case "volume":
		response, err := readEngineVolume(ctx, p.client, p.runtime, target.name)
		if err != nil {
			return state, engineResourceMissing(err)
		}
		op := response.Labels[operationLabel]
		if response.Name != target.name || response.Driver != "local" || response.Scope != "local" ||
			len(response.Options) != 0 || response.CreatedAt.IsZero() || response.Labels[ownerLabel] != p.Name ||
			!validLabel.MatchString(op) {
			return state, ErrConflict
		}
		binding := response.CreatedAt.UTC().Format(time.RFC3339Nano) + "\x00" + op
		if p.runtime == "podman" {
			binding = "podman-native-volume\x00" + binding
		}
		identity := digest([]byte(binding))
		return engineResourceState{identity: identity, operation: op}, nil
	default:
		return state, ErrInvalid
	}
}

func (p resourceEngine) resourceLabels() (owner, operation string) {
	if p.runtime == "docker" {
		return "io.plumego.docker.owner", "io.plumego.docker.operation"
	}
	return podmanOwnerLabel, podmanOperationLabel
}

func engineResourceMissing(err error) error {
	if err == errDockerAbsent {
		return nil
	}
	return err
}

func (p resourceEngine) getResource(ctx context.Context, target engineResourceTarget, response any) error {
	return dockerGet(ctx, p.client, "http://docker", target.inspectPath(), "", response)
}

func (t engineResourceTarget) inspectPath() string {
	switch t.kind {
	case "image":
		return "/images/" + url.PathEscape(t.name) + "/json"
	case "network":
		return "/networks/" + url.PathEscape(t.name)
	default:
		return "/volumes/" + url.PathEscape(t.name)
	}
}

type engineContainerReferences struct {
	ImageID         string
	Mounts          []struct{ Type, Name string }
	NetworkSettings struct {
		Networks map[string]struct{ NetworkID string }
	}
}

func (p resourceEngine) resourceAttached(ctx context.Context, target engineResourceTarget, identity string) (bool, error) {
	// Podman 的兼容过滤器可能漏掉尚未启动的容器。使用包含已停止容器的清单并按实际引用核对。
	var containers []engineContainerReferences
	if err := dockerGet(ctx, p.client, "http://docker", "/containers/json", "all=1", &containers); err != nil {
		return false, err
	}
	if containers == nil {
		return false, errObservation
	}
	for _, container := range containers {
		switch target.kind {
		case "image":
			imageID := strings.TrimPrefix(container.ImageID, "sha256:")
			if !validSHA(imageID) {
				return false, errObservation
			}
			if imageID == identity {
				return true, nil
			}
		case "network":
			for name, endpoint := range container.NetworkSettings.Networks {
				if name == target.name || endpoint.NetworkID == identity {
					return true, nil
				}
			}
		case "volume":
			for _, mount := range container.Mounts {
				if mount.Type == "volume" && mount.Name == target.name {
					return true, nil
				}
			}
		default:
			return false, ErrInvalid
		}
	}
	return false, nil
}

func (p resourceEngine) mutate(ctx context.Context, target engineResourceTarget, current engineResourceState, operation string, creating bool, auth string) error {
	if !creating {
		path := target.inspectPath()
		values := url.Values{"force": {"false"}}
		switch target.kind {
		case "image":
			path = strings.TrimSuffix(path, "/json")
			values.Set("noprune", "true")
		case "network":
			path = "/networks/" + url.PathEscape(current.identity)
		}
		return p.sendResource(ctx, http.MethodDelete, path+"?"+values.Encode(), nil, false, "")
	}
	ownerLabel, operationLabel := p.resourceLabels()
	labels := map[string]string{ownerLabel: p.Name, operationLabel: operation}
	var path string
	var input any
	switch target.kind {
	case "image":
		return p.pullImage(ctx, target.name, auth)
	case "network":
		path = "/networks/create"
		input = struct {
			Name, Driver string
			Internal     bool
			Labels       map[string]string
		}{target.name, "bridge", target.internal, labels}
	case "volume":
		path = "/volumes/create"
		input = struct {
			Name, Driver string
			Labels       map[string]string
		}{target.name, "local", labels}
	default:
		return ErrInvalid
	}
	return p.sendResource(ctx, http.MethodPost, path, input, false, "")
}

func (p resourceEngine) pullImage(ctx context.Context, reference, auth string) error {
	values := url.Values{"fromImage": {reference}}
	return p.sendResource(ctx, http.MethodPost, "/images/create?"+values.Encode(), nil, true, auth)
}

func (p resourceEngine) sendResource(ctx context.Context, method, path string, input any, pull bool, auth string) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if pull {
		if auth != "" {
			req.Header.Set("X-Registry-Auth", auth)
		}
		return executeEngineWrite(p.client, req, 4<<20, readImagePullStatus)
	}
	return executeEngineWrite(p.client, req, 4<<20, nil)
}

func readImagePullStatus(body io.Reader) error {
	decoder := json.NewDecoder(body)
	for {
		var message struct {
			Error       string
			ErrorDetail *struct{ Message string }
		}
		if err := decoder.Decode(&message); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return errors.New("invalid image pull progress response")
		}
		if message.Error != "" || message.ErrorDetail != nil && message.ErrorDetail.Message != "" {
			return errors.New("image pull failure reported by the engine")
		}
	}
}
