package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/internal/provider"
)

const maxWatchEvents = 256

var errWatchTransport = errors.New("watch transport interrupted")
var errWatchInternal = fmt.Errorf("watch ended with an internal error: %w", &provider.Failure{Kind: provider.Transient})

type watchStreamReader struct {
	source      io.Reader
	interrupted bool
}

func (r *watchStreamReader) Read(p []byte) (int, error) {
	if r.interrupted {
		return 0, errWatchTransport
	}
	n, err := r.source.Read(p)
	if err != nil && err != io.EOF {
		// Preserve the interruption if the JSON decoder first consumes buffered events.
		r.interrupted = true
		return n, errWatchTransport
	}
	return n, err
}

type watchEvent struct {
	Type   string          `json:"type"`
	Object json.RawMessage `json:"object"`
}

func (c *Client) watch(ctx context.Context, source workloadSource, base collectionSnapshot, budget *observationBudget) (collectionSnapshot, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	items := make(map[string]provider.ClusterWorkload, len(base.items))
	var failures map[string]provider.JobFailureObservation
	if source.kind == "Job" {
		failures = make(map[string]provider.JobFailureObservation)
	}
	for _, item := range base.items {
		if _, exists := items[item.Name]; exists {
			return collectionSnapshot{}, invalid
		}
		items[item.Name] = item
		rememberJobFailure(failures, item)
	}
	query := url.Values{"watch": {"true"}, "allowWatchBookmarks": {"true"}, "resourceVersion": {base.version}, "timeoutSeconds": {"5"}}
	resp, err := c.openJSON(ctx, source.path(), query)
	if err != nil {
		return collectionSnapshot{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	stream := &watchStreamReader{source: resp.Body}
	bounded := &io.LimitedReader{R: budget.reader(stream), N: maxPageBytes + 1}
	decoder := json.NewDecoder(bounded)
	version := base.version
	for i := 0; i < maxWatchEvents; i++ {
		var event watchEvent
		err := decoder.Decode(&event)
		if err != nil && ctx.Err() != nil {
			return collectionSnapshot{}, ctx.Err()
		}
		if bounded.N == 0 {
			return collectionSnapshot{}, invalid
		}
		if err != nil {
			interrupted := err == errWatchTransport
			if interrupted && resp.Uncompressed {
				return collectionSnapshot{}, invalid
			}
			if err == io.EOF || (i > 0 && (interrupted || errors.Is(err, io.ErrUnexpectedEOF))) {
				break
			}
			if interrupted {
				return collectionSnapshot{}, &provider.Failure{Kind: provider.Transient}
			}
			return collectionSnapshot{}, invalid
		}
		checkpoint, err := event.apply(source, items, failures)
		if err != nil {
			if !resp.Uncompressed && provider.IsFailure(err, provider.ExpiredCursor) {
				return collectionSnapshot{jobFailures: failures}, err
			}
			return collectionSnapshot{}, err
		}
		version = checkpoint
	}
	if resp.Uncompressed {
		// Even when the event ceiling is reached, read the compressed stream to completion
		// within the byte budget and validate its tail.
		_, err := io.Copy(io.Discard, bounded)
		if ctx.Err() != nil {
			return collectionSnapshot{}, ctx.Err()
		}
		if err != nil || bounded.N == 0 {
			return collectionSnapshot{}, invalid
		}
	}
	updated := collectionSnapshot{version: version, cronDetails: base.cronDetails, items: make([]provider.ClusterWorkload, 0, len(items)), jobFailures: failures}
	for _, item := range items {
		updated.items = append(updated.items, item)
	}
	return updated, nil
}

func (event watchEvent) apply(source workloadSource, items map[string]provider.ClusterWorkload, failures map[string]provider.JobFailureObservation) (string, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if event.Type == "ERROR" {
		return "", watchStatusError(event.Object)
	}
	var object workloadObject
	if err := json.Unmarshal(event.Object, &object); err != nil || !validResourceVersion(object.Metadata.ResourceVersion) ||
		(object.Kind != "" && object.Kind != source.kind) || (object.Version != "" && object.Version != source.version) {
		return "", invalid
	}
	version := object.Metadata.ResourceVersion
	if event.Type == "BOOKMARK" {
		if object.Metadata.Namespace != "" && object.Metadata.Namespace != source.namespace {
			return "", invalid
		}
		return version, nil
	}
	item, valid := source.project(object)
	if !valid {
		return "", invalid
	}
	previous, exists := items[item.Name]
	switch event.Type {
	case "ADDED", "MODIFIED":
		if exists && previous.UID != item.UID || !exists && len(items) >= provider.MaxClusterWorkloads {
			return "", invalid
		}
		items[item.Name] = item
	case "DELETED":
		if exists && previous.UID == item.UID {
			rememberJobFailure(failures, previous)
			delete(items, item.Name)
		}
	default:
		return "", invalid
	}
	rememberJobFailure(failures, item)
	return version, nil
}

func watchStatusError(raw json.RawMessage) error {
	var status struct {
		Kind    string `json:"kind"`
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Details struct {
			RetryAfterSeconds int64 `json:"retryAfterSeconds"`
		} `json:"details"`
	}
	if json.Unmarshal(raw, &status) != nil || status.Kind != "Status" {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch status.Code {
	case http.StatusGone:
		return &provider.Failure{Kind: provider.ExpiredCursor}
	case http.StatusInternalServerError:
		if status.Reason == "InternalError" {
			return errWatchInternal
		}
	case http.StatusTooManyRequests:
		delay := time.Duration(max(0, min(status.Details.RetryAfterSeconds, 86400))) * time.Second
		return &provider.Failure{Kind: provider.Throttled, RetryAfter: delay}
	}
	if status.Code == 0 && (status.Reason == "Expired" || status.Reason == "Gone") {
		return &provider.Failure{Kind: provider.ExpiredCursor}
	}
	return responseFailure(&http.Response{StatusCode: status.Code})
}
