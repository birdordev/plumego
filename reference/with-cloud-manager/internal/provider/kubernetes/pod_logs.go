package kubernetes

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"with-cloud-manager/internal/provider"
)

func (c *Client) ReadPodLog(ctx context.Context, namespace, name, uid, container string, previous bool, lines int) ([]provider.DiagnosticLine, error) {
	if !slices.Contains(c.config.Namespaces, namespace) || !provider.ValidWorkloadName(name) || !provider.ValidWorkloadUID(uid) ||
		!provider.ValidWorkloadNamespace(container) || lines < 1 || lines > 500 {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	path := "/api/v1/namespaces/" + namespace + "/pods/" + name
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	check := func() error {
		var raw podMonitorObject
		if err := c.get(ctx, path, nil, maxPageBytes, nil, &raw); err != nil {
			return err
		}
		pod, err := raw.project(namespace)
		if err != nil || pod.UID != uid || pod.Name != name ||
			!slices.ContainsFunc(pod.Containers, func(item provider.MonitoredContainer) bool { return item.Name == container }) {
			return &provider.Failure{Kind: provider.PreconditionFailed}
		}
		return nil
	}
	if err := check(); err != nil {
		return nil, err
	}
	query := url.Values{"container": {container}, "previous": {strconv.FormatBool(previous)},
		"tailLines": {strconv.Itoa(lines)}, "limitBytes": {"65536"}, "timestamps": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+path+"/log?"+query.Encode(), nil)
	if err != nil {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("Authorization", "Bearer "+c.config.Token)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &provider.Failure{Kind: provider.Transient}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, responseFailure(resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(raw) > 65536 {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if err := check(); err != nil {
		return nil, err
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	return provider.ProjectDiagnosticLines(raw, lines), nil
}
