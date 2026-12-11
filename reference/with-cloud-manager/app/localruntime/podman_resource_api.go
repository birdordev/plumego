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
		attached, err := p.resourceAttached(ctx, "ancestor", response.ID)
		return podmanResourceState{identity: sum, size: response.Size, attached: attached || len(response.RepoTags) != 0}, err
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
		attached, err := p.resourceAttached(ctx, "network", response.ID)
		return podmanResourceState{identity: response.ID, operation: response.Labels[podmanOperationLabel],
			attached: attached || len(response.Containers) != 0}, err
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
		attached, err := p.resourceAttached(ctx, "volume", target.name)
		identity := digest([]byte(response.CreatedAt.UTC().Format(time.RFC3339Nano) + "\x00" + op))
		return podmanResourceState{identity: identity, operation: op, attached: attached}, err
	default:
		return state, ErrInvalid
	}
}

func podmanResourceMissing(err error) error {
	if errors.Is(err, errDockerAbsent) {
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

func (p podmanResources) resourceAttached(ctx context.Context, filter, value string) (bool, error) {
	raw, err := json.Marshal(map[string][]string{filter: {value}})
	if err != nil {
		return false, err
	}
	query := url.Values{"all": {"1"}, "filters": {string(raw)}}.Encode()
	var containers []json.RawMessage
	if err := dockerGet(ctx, p.client, "http://docker", "/containers/json", query, &containers); err != nil || containers == nil {
		return false, errObservation
	}
	return len(containers) > 0, nil
}

func (p podmanResources) mutate(ctx context.Context, target podmanResourceTarget, operation string, creating bool) {
	if !creating {
		path := target.inspectPath()
		values := url.Values{"force": {"false"}}
		if target.kind == "image" {
			path = strings.TrimSuffix(path, "/json")
			values.Set("noprune", "true")
		}
		p.sendResource(ctx, http.MethodDelete, path+"?"+values.Encode(), nil)
		return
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
	}
	p.sendResource(ctx, http.MethodPost, path, input)
}

func (p podmanResources) sendResource(ctx context.Context, method, path string, input any) {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, body)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := p.client.Do(req)
	if err != nil {
		return
	}
	// Observation resolves the result even when the engine accepted the write before a response failure.
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<20))
	_ = response.Body.Close()
}
