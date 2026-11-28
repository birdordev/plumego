package cmdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
)

type HTTPStatusError struct{ Status int }

func (e HTTPStatusError) Error() string {
	return fmt.Sprintf("CMDB snapshot API returned HTTP %d", e.Status)
}

var ErrSourceUnavailable = errors.New("CMDB snapshot API request failed")

const MaxRetainedChangeGenerations = 32

type SyncOptions struct {
	Removals                RemovalPolicy
	RetainChangeGenerations int
}

func (o SyncOptions) Valid() bool {
	return o.Removals.Valid() && o.RetainChangeGenerations >= 0 && o.RetainChangeGenerations <= MaxRetainedChangeGenerations
}

func (s Store) Sync(ctx context.Context, base *url.URL, project Project, token string, transport http.RoundTripper, options SyncOptions) (Receipt, error) {
	if !options.Valid() {
		return Receipt{}, errors.New("invalid CMDB synchronization options")
	}
	key := MirrorKey{Source: base.String(), Scope: project}
	generation, err := s.reserve(ctx, key)
	if err != nil {
		return Receipt{}, err
	}
	body, err := fetchSnapshot(ctx, base, project, token, transport)
	if err != nil {
		return Receipt{}, err
	}
	defer func() { _ = body.Close() }()
	result, err := s.apply(ctx, key, generation, body, options)
	if err != nil && ctx.Err() != nil {
		return Receipt{}, ctx.Err()
	}
	return result, err
}

func (s Store) PreviewRemovals(ctx context.Context, base *url.URL, project Project, token string, transport http.RoundTripper) (RemovalPreview, error) {
	body, err := fetchSnapshot(ctx, base, project, token, transport)
	if err != nil {
		return RemovalPreview{}, err
	}
	defer func() { _ = body.Close() }()
	result, err := s.preview(ctx, MirrorKey{Source: base.String(), Scope: project}, body)
	if err != nil && ctx.Err() != nil {
		return RemovalPreview{}, ctx.Err()
	}
	return result, err
}

func fetchSnapshot(ctx context.Context, base *url.URL, project Project, token string, transport http.RoundTripper) (io.ReadCloser, error) {
	target := base.JoinPath("v1", "tenants", url.PathEscape(project.Tenant), "projects", url.PathEscape(project.Project), "governance", "cmdb-snapshot")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("invalid CMDB snapshot request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", MediaType)
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrSourceUnavailable
	}
	if err := checkSnapshotResponse(response); err != nil {
		_ = response.Body.Close()
		return nil, err
	}
	return response.Body, nil
}

func checkSnapshotResponse(response *http.Response) error {
	if response.StatusCode != http.StatusOK {
		return HTTPStatusError{Status: response.StatusCode}
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != MediaType {
		return ErrInvalidSnapshot
	}
	if response.ContentLength > maxSnapshotBytes {
		return ErrSnapshotLimit
	}
	return nil
}
