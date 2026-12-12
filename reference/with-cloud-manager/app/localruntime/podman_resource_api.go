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

func (p podmanResources) observe(ctx context.Context, target podmanResourceTarget) (podmanResourceState, error) {
	state, err := p.readResource(ctx, target)
	if err != nil || state.identity == "" || state.attached {
		return state, err
	}
	state.attached, err = p.resourceAttached(ctx, target, state.identity)
	return state, err
}

func (p podmanResources) readResource(ctx context.Context, target podmanResourceTarget) (podmanResourceState, error) {
	var state podmanResourceState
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
			return state, podmanResourceMissing(err)
		}
		sum := strings.TrimPrefix(response.ID, "sha256:")
		_, pinned, _ := strings.Cut(target.name, "@")
		if !validSHA(sum) || response.Size < 0 || (!slices.Contains(response.RepoDigests, target.name) && response.Digest != pinned) {
			return state, ErrConflict
		}
		return podmanResourceState{identity: sum, size: response.Size, attached: len(response.RepoTags) != 0}, nil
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
			return state, podmanResourceMissing(err)
		}
		if !validSHA(response.ID) || response.Name != target.name || response.Driver != "bridge" ||
			response.Scope != "local" || response.Internal != target.internal || response.Labels[podmanOwnerLabel] != p.Name ||
			!validLabel.MatchString(response.Labels[podmanOperationLabel]) {
			return state, ErrConflict
		}
		return podmanResourceState{identity: response.ID, operation: response.Labels[podmanOperationLabel],
			attached: len(response.Containers) != 0}, nil
	case "volume":
		var response volumeObservation
		if err := p.getResource(ctx, target, &response); err != nil {
			return state, podmanResourceMissing(err)
		}
		op := response.Labels[podmanOperationLabel]
		if response.Name != target.name || response.Driver != "local" || response.Scope != "local" ||
			len(response.Options) != 0 || response.CreatedAt.IsZero() || response.Labels[podmanOwnerLabel] != p.Name ||
			!validLabel.MatchString(op) {
			return state, ErrConflict
		}
		identity := digest([]byte(response.CreatedAt.UTC().Format(time.RFC3339Nano) + "\x00" + op))
		return podmanResourceState{identity: identity, operation: op}, nil
	default:
		return state, ErrInvalid
	}
}

func podmanResourceMissing(err error) error {
	if err == errDockerAbsent {
		return nil
	}
	return err
}

func (p podmanResources) getResource(ctx context.Context, target podmanResourceTarget, response any) error {
	return dockerGet(ctx, p.client, "http://docker", target.inspectPath(), "", response)
}

func (t podmanResourceTarget) inspectPath() string {
	switch t.kind {
	case "image":
		return "/images/" + url.PathEscape(t.name) + "/json"
	case "network":
		return "/networks/" + url.PathEscape(t.name)
	default:
		return "/volumes/" + url.PathEscape(t.name)
	}
}

type podmanContainerReferences struct {
	ImageID         string
	Mounts          []struct{ Type, Name string }
	NetworkSettings struct {
		Networks map[string]struct{ NetworkID string }
	}
}

func (p podmanResources) resourceAttached(ctx context.Context, target podmanResourceTarget, identity string) (bool, error) {
	// Podman 的兼容过滤器可能漏掉尚未启动的容器。使用包含已停止容器的清单并按实际引用核对。
	var containers []podmanContainerReferences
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

func (p podmanResources) mutate(ctx context.Context, target podmanResourceTarget, current podmanResourceState, operation string, creating bool) error {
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
		return p.sendResource(ctx, http.MethodDelete, path+"?"+values.Encode(), nil, false)
	}
	labels := map[string]string{podmanOwnerLabel: p.Name, podmanOperationLabel: operation}
	var path string
	var input any
	switch target.kind {
	case "image":
		values := url.Values{"fromImage": {target.name}}
		path = "/images/create?" + values.Encode()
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
	return p.sendResource(ctx, http.MethodPost, path, input, target.kind == "image")
}

func (p podmanResources) sendResource(ctx context.Context, method, path string, input any, pull bool) error {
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
		return executeEngineWrite(p.client, req, 4<<20, readPodmanPullStatus)
	}
	return executeEngineWrite(p.client, req, 4<<20, nil)
}

func readPodmanPullStatus(body io.Reader) error {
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
			return err
		}
		if message.Error != "" || message.ErrorDetail != nil && message.ErrorDetail.Message != "" {
			return errors.New("image pull failure reported by Podman")
		}
	}
}
