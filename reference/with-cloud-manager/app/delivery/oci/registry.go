package oci

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	errRegistryStatus = errors.New("unexpected registry response")
	errRegistryDigest = errors.New("registry digest readback mismatch")
)

type registry struct {
	client     *http.Client
	base       url.URL
	repository string
	username   string
	password   string
}

func connectRegistry(target Destination) (registry, error) {
	endpoint, err := url.Parse("https://" + target.Authority)
	if err != nil || endpoint.Host != target.Authority || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		!ValidRepository(target.Repository) || (target.Username == "") != (target.Password == "") {
		return registry{}, errors.New("invalid site registry destination")
	}
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{RootCAs: target.Roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		DisableCompression:    true,
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return registry{client, *endpoint, target.Repository, target.Username, target.Password}, nil
}

func (r registry) endpoint(suffix string) url.URL {
	target := r.base
	target.Path = "/v2/" + r.repository + suffix
	return target
}

func (r registry) request(ctx context.Context, method string, target url.URL, payload io.Reader, size int64, media string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target.String(), payload)
	if err != nil {
		return nil, errors.New("invalid registry request")
	}
	req.Header.Set("Accept", manifestAccept)
	req.ContentLength = size
	if media != "" {
		req.Header.Set("Content-Type", media)
	}
	if r.username != "" {
		req.SetBasicAuth(r.username, r.password)
	}
	res, err := r.client.Do(req)
	if err != nil {
		// 请求 URL 可能含上传令牌，错误中只保留阶段和取消状态。
		return nil, errors.Join(errors.New("registry connection, TLS or request failed"), ctx.Err())
	}
	return res, nil
}

func registryStatus(res *http.Response, expected int) error {
	return fmt.Errorf("%w: got %d, expected %d", errRegistryStatus, res.StatusCode, expected)
}

func (r registry) readBlob(ctx context.Context, d descriptor) (_ bool, retErr error) {
	res, err := r.request(ctx, http.MethodHead, r.endpoint("/blobs/"+d.Digest), nil, 0, "")
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, res.Body.Close()) }()
	switch res.StatusCode {
	case http.StatusNotFound:
		return false, nil
	case http.StatusOK:
		if res.Header.Get("Docker-Content-Digest") != d.Digest || res.ContentLength != d.Size {
			return false, errRegistryDigest
		}
		return true, nil
	default:
		return false, registryStatus(res, http.StatusOK)
	}
}

func (r registry) readManifest(ctx context.Context, d descriptor, reference string) (_ bool, retErr error) {
	res, err := r.request(ctx, http.MethodGet, r.endpoint("/manifests/"+reference), nil, 0, "")
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, res.Body.Close()) }()
	if res.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if res.StatusCode != http.StatusOK {
		return false, registryStatus(res, http.StatusOK)
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != d.MediaType || res.Header.Get("Docker-Content-Digest") != d.Digest {
		return false, errRegistryDigest
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, d.Size+1))
	if err != nil || int64(len(data)) != d.Size || checksum(data) != d.Digest {
		return false, errors.Join(errRegistryDigest, err)
	}
	return true, nil
}

func (r registry) ensureManifest(ctx context.Context, source layout, d descriptor, reference string) (bool, error) {
	current, err := r.readManifest(ctx, d, reference)
	if err != nil || current {
		return false, err
	}
	data, err := source.metadata(d)
	if err != nil {
		return false, err
	}
	target := r.endpoint("/manifests/" + reference)
	if err := r.put(ctx, target, bytes.NewReader(data), d, d.MediaType); err != nil {
		return false, err
	}
	current, err = r.readManifest(ctx, d, reference)
	if err != nil || !current {
		return false, errors.Join(errRegistryDigest, err)
	}
	return true, nil
}

func (r registry) ensureBlob(ctx context.Context, source layout, d descriptor) (_ bool, retErr error) {
	current, err := r.readBlob(ctx, d)
	if err != nil || current {
		return false, err
	}
	file, err := source.open(d.path(), d.Size)
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	target, err := r.startUpload(ctx, d)
	if err != nil {
		return false, err
	}
	var reader io.Reader
	if d.Size != 0 {
		reader = io.NewSectionReader(file, 0, d.Size)
	}
	if err := r.put(ctx, target, reader, d, "application/octet-stream"); err != nil {
		return false, err
	}
	current, err = r.readBlob(ctx, d)
	if err != nil || !current {
		return false, errors.Join(errRegistryDigest, err)
	}
	return true, nil
}

func (r registry) startUpload(ctx context.Context, d descriptor) (_ url.URL, retErr error) {
	start := r.endpoint("/blobs/uploads/")
	res, err := r.request(ctx, http.MethodPost, start, nil, 0, "")
	if err != nil {
		return url.URL{}, err
	}
	defer func() { retErr = errors.Join(retErr, res.Body.Close()) }()
	if res.StatusCode != http.StatusAccepted {
		return url.URL{}, registryStatus(res, http.StatusAccepted)
	}
	raw := res.Header.Get("Location")
	location, err := start.Parse(raw)
	if err != nil || raw == "" || location.Scheme != r.base.Scheme || location.Host != r.base.Host ||
		location.User != nil || location.Fragment != "" || location.RawPath != "" ||
		!strings.HasPrefix(location.Path, start.Path) {
		return url.URL{}, errors.New("invalid registry upload location")
	}
	id := strings.TrimPrefix(location.Path, start.Path)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return url.URL{}, errors.New("invalid registry upload location")
	}
	query, err := url.ParseQuery(location.RawQuery)
	if err != nil || query.Has("digest") {
		return url.URL{}, errors.New("invalid registry upload query")
	}
	// 保留仓库提供的查询字符串，追加内容摘要。
	if location.RawQuery != "" {
		location.RawQuery += "&"
	}
	location.RawQuery += "digest=" + url.QueryEscape(d.Digest)
	return *location, nil
}

func (r registry) put(ctx context.Context, target url.URL, body io.Reader, d descriptor, media string) (retErr error) {
	res, err := r.request(ctx, http.MethodPut, target, body, d.Size, media)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, res.Body.Close()) }()
	if res.StatusCode != http.StatusCreated {
		return registryStatus(res, http.StatusCreated)
	}
	if res.Header.Get("Docker-Content-Digest") != d.Digest {
		return errRegistryDigest
	}
	return nil
}
