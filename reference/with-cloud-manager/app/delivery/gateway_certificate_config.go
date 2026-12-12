package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
)

const caddyAppsPath = "/config/apps"
const caddyCertificateConfigLimit = 2 << 20

type gatewayCertificateConfig struct {
	body             []byte
	etag             string
	apps             map[string]json.RawMessage
	tls              map[string]json.RawMessage
	loaders          map[string]json.RawMessage
	entries          []json.RawMessage
	position         int
	previousChainSHA string
}

type caddyCertificateFile struct {
	Certificate string   `json:"certificate"`
	Key         string   `json:"key"`
	Tags        []string `json:"tags"`
	Format      string   `json:"format,omitempty"`
}

func gatewayCertificateTag(domain string) string { return "plumego-cert-" + domain }

func (g *Gateway) certificateConfig(ctx context.Context, domain string) (gatewayCertificateConfig, error) {
	var cfg gatewayCertificateConfig
	var err error
	cfg.body, cfg.etag, err = g.readCaddyApps(ctx)
	if err != nil {
		return cfg, err
	}
	var app struct {
		Servers map[string]struct {
			Routes   []gatewayRoute    `json:"routes"`
			Policies []json.RawMessage `json:"tls_connection_policies"`
		} `json:"servers"`
	}
	if json.Unmarshal(cfg.body, &cfg.apps) != nil || json.Unmarshal(cfg.apps["http"], &app) != nil ||
		json.Unmarshal(cfg.apps["tls"], &cfg.tls) != nil || json.Unmarshal(cfg.tls["certificates"], &cfg.loaders) != nil ||
		json.Unmarshal(cfg.loaders["load_files"], &cfg.entries) != nil || cfg.entries == nil || len(cfg.entries) > 64 {
		return cfg, errGatewayCertificate
	}
	server, ok := app.Servers[g.profile.Name]
	routes, err := json.Marshal(server.Routes)
	if err != nil || !ok || !bytes.Equal(routes, g.routes) || !hasCertificateSelector(server.Policies, domain) {
		return cfg, errGatewayCertificate
	}
	cfg.position = -1
	for i, entry := range cfg.entries {
		var item caddyCertificateFile
		if json.Unmarshal(entry, &item) != nil || !safeAbsolute(item.Certificate) || !safeAbsolute(item.Key) {
			return cfg, errGatewayCertificate
		}
		if slices.Contains(item.Tags, gatewayCertificateTag(domain)) {
			if cfg.position >= 0 || len(item.Tags) != 1 || item.Format != "" && item.Format != "pem" {
				return cfg, errGatewayCertificate
			}
			cfg.position = i
		}
	}
	return cfg, nil
}

func (g *Gateway) readCaddyApps(ctx context.Context) ([]byte, string, error) {
	body, etag, err := g.certificateRequest(ctx, http.MethodGet, "", nil)
	if err != nil {
		return nil, "", err
	}
	if len(etag) > 512 || !strings.HasPrefix(etag, `"`+caddyAppsPath+" ") || !strings.HasSuffix(etag, `"`) {
		return nil, "", errGatewayCertificate
	}
	body, err = canonicalCertificateConfig(body)
	return body, etag, err
}

func hasCertificateSelector(policies []json.RawMessage, domain string) bool {
	for _, raw := range policies {
		var policy struct {
			Match     map[string]json.RawMessage `json:"match"`
			Selection struct {
				Tags []string `json:"any_tag"`
			} `json:"certificate_selection"`
		}
		if json.Unmarshal(raw, &policy) != nil || len(policy.Match) != 1 {
			return false
		}
		var names []string
		if json.Unmarshal(policy.Match["sni"], &names) != nil || len(names) == 0 {
			return false
		}
		for _, name := range names {
			if !validDomain(name) {
				return false
			}
		}
		if slices.Contains(names, domain) {
			return len(names) == 1 && slices.Equal(policy.Selection.Tags, []string{gatewayCertificateTag(domain)})
		}
	}
	return false
}

func (cfg gatewayCertificateConfig) desired(domain, dir string) ([]byte, error) {
	entry := caddyCertificateFile{Certificate: filepath.Join(dir, gatewayCertificateFile),
		Key: filepath.Join(dir, gatewayPrivateKeyFile), Tags: []string{gatewayCertificateTag(domain)}}
	raw, err := json.Marshal(entry)
	if err != nil {
		return nil, errGatewayCertificate
	}
	cfg.entries = slices.Clone(cfg.entries)
	if cfg.position < 0 {
		if len(cfg.entries) >= 64 {
			return nil, errGatewayCertificate
		}
		cfg.entries = append(cfg.entries, raw)
	} else {
		cfg.entries[cfg.position] = raw
	}
	if cfg.loaders["load_files"], err = json.Marshal(cfg.entries); err != nil {
		return nil, errGatewayCertificate
	}
	if cfg.tls["certificates"], err = json.Marshal(cfg.loaders); err != nil {
		return nil, errGatewayCertificate
	}
	if cfg.apps["tls"], err = json.Marshal(cfg.tls); err != nil {
		return nil, errGatewayCertificate
	}
	body, err := json.Marshal(cfg.apps)
	if err != nil {
		return nil, errGatewayCertificate
	}
	return canonicalCertificateConfig(body)
}

func canonicalCertificateConfig(body []byte) ([]byte, error) {
	var data any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&data) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errGatewayCertificate
	}
	out, err := json.Marshal(data)
	if err != nil {
		return nil, errGatewayCertificate
	}
	return out, nil
}

func (g *Gateway) certificateRequest(ctx context.Context, method, etag string, data []byte) (_ []byte, _ string, retErr error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+caddyAppsPath, bytes.NewReader(data))
	if err != nil {
		return nil, "", errGatewayCertificate
	}
	if method == http.MethodPatch {
		req.Header.Set("If-Match", etag)
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil
	}
	response, err := g.client.Do(req)
	if err != nil {
		return nil, "", errGatewayCertificate
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			retErr = errors.Join(retErr, errGatewayCertificate)
		}
	}()
	if response.StatusCode == http.StatusPreconditionFailed {
		return nil, "", errors.New("gateway configuration changed before certificate write")
	}
	if response.StatusCode != http.StatusOK {
		return nil, "", errGatewayCertificate
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, caddyCertificateConfigLimit+1))
	if err != nil || len(body) > caddyCertificateConfigLimit {
		return nil, "", errGatewayCertificate
	}
	return body, response.Header.Get("Etag"), nil
}
