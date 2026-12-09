package kubernetes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) ReadPodLog(ctx context.Context, namespace, name, uid, container string, previous bool, lines int) ([]provider.PodLogLine, error) {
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
	return projectPodLogs(raw, lines), nil
}

func projectPodLogs(raw []byte, limit int) []provider.PodLogLine {
	lines := bufio.NewScanner(bytes.NewReader(raw))
	lines.Buffer(make([]byte, 2048), 65537)
	result := []provider.PodLogLine{}
	for len(result) < limit && lines.Scan() {
		text := lines.Text()
		timestamp, body, ok := strings.Cut(text, " ")
		at, err := time.Parse(time.RFC3339Nano, timestamp)
		if !ok || err != nil {
			continue
		}
		record := provider.PodLogLine{Time: at, Level: "unknown", Code: "other"}
		var wire struct {
			Level   string `json:"level"`
			Message string `json:"message"`
			Msg     string `json:"msg"`
		}
		if json.Unmarshal([]byte(body), &wire) == nil {
			switch strings.ToLower(wire.Level) {
			case "debug", "info", "warn", "error":
				record.Level = strings.ToLower(wire.Level)
			case "warning":
				record.Level = "warn"
			case "fatal", "panic":
				record.Level = "error"
			}
			body = wire.Message + " " + wire.Msg
		}
		body = strings.ToLower(body)
		for _, pattern := range []struct{ phrase, code string }{
			{"out of memory", "out_of_memory"}, {"connection refused", "connection_refused"}, {"panic", "panic"}, {"timeout", "timeout"},
			{"health check", "health_check"}, {"starting", "startup"}, {"shutdown", "shutdown"},
		} {
			if strings.Contains(body, pattern.phrase) {
				record.Code = pattern.code
				break
			}
		}
		// 采集只传递固定诊断代码和级别，原始文本留在集群。
		result = append(result, record)
	}
	return result
}
