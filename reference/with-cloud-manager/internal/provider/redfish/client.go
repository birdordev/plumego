package redfish

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/siteendpoint"
)

const rootPath = "/redfish/v1/"
const maxDocument = 2 << 20
const zeroUUID = "00000000-0000-0000-0000-000000000000"

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var siteID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type Config struct {
	Endpoint                    string   `json:"endpoint"`
	UUID                        string   `json:"service_uuid"`
	Site                        string   `json:"site"`
	User                        string   `json:"username"`
	Password                    string   `json:"password"`
	AuthMode                    string   `json:"auth_mode,omitempty"`
	CAPEM                       string   `json:"ca_pem,omitempty"`
	EndpointNetworks            []string `json:"allowed_endpoint_cidrs,omitempty"`
	InventoryStorage            bool     `json:"inventory_storage,omitempty"`
	InventoryNetwork            bool     `json:"inventory_network,omitempty"`
	InventoryFirmware           bool     `json:"inventory_firmware,omitempty"`
	InventoryChassisHealth      bool     `json:"inventory_chassis_health,omitempty"`
	InventoryChassisTemperature bool     `json:"inventory_chassis_temperature,omitempty"`
	AllowPXE                    bool     `json:"allow_pxe,omitempty"`
	AllowPower                  bool     `json:"allow_power,omitempty"`
	AllowEventSubscriptions     bool     `json:"allow_event_subscriptions,omitempty"`
}

type link struct {
	ID string `json:"@odata.id"`
}

type serviceRoot struct {
	UUID         string `json:"UUID"`
	Systems      link   `json:"Systems"`
	EventService link   `json:"EventService"`
	Links        struct {
		Sessions link `json:"Sessions"`
	} `json:"Links"`
}

type Client struct {
	config         Config
	beforeCall     func(context.Context, RequestClass) error
	ownedTransport bool
	base           *url.URL
	http           http.Client
	systems        string
	eventService   string
	session        atomic.Pointer[bmcSession]
}

func Connect(ctx context.Context, cfg Config, transport http.RoundTripper) (*Client, error) {
	return ConnectWithRequestBudget(ctx, cfg, transport, nil)
}

// ConnectWithReadBudget 在服务身份核验、集合和设备读取前检查额度与当前租约。
func ConnectWithReadBudget(ctx context.Context, cfg Config, transport http.RoundTripper, beforeRead func(context.Context, bool) error) (*Client, error) {
	if beforeRead == nil {
		return Connect(ctx, cfg, transport)
	}
	return ConnectWithRequestBudget(ctx, cfg, transport, func(ctx context.Context, class RequestClass) error {
		if class == RequestCleanup {
			// 已创建的会话在任务结束或租约失效后仍需释放。
			return nil
		}
		return beforeRead(ctx, class == RequestIdentity || class == RequestLogin)
	})
}

// ConnectWithRequestBudget 允许现场预检为会话注销预留请求额度。
func ConnectWithRequestBudget(ctx context.Context, cfg Config, transport http.RoundTripper, beforeCall func(context.Context, RequestClass) error) (*Client, error) {
	base, err := url.Parse(cfg.Endpoint)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.Opaque != "" || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		base.RawPath != "" || (base.Path != "" && base.Path != "/") ||
		(cfg.AuthMode != "" && cfg.AuthMode != "basic" && cfg.AuthMode != sessionAuth) ||
		!ValidUUID(cfg.UUID) || !siteID.MatchString(cfg.Site) ||
		!credential(cfg.User, 256) || strings.Contains(cfg.User, ":") || !credential(cfg.Password, 4096) {
		return nil, errors.New("invalid Redfish profile")
	}
	networks, err := siteendpoint.Parse(cfg.EndpointNetworks)
	if err != nil {
		return nil, err
	}
	owned := transport == nil
	if !owned && len(networks) != 0 {
		return nil, errors.New("endpoint network policy requires the built-in Redfish transport")
	}
	if owned {
		transport, err = newTransport(base, cfg.CAPEM, networks)
		if err != nil {
			return nil, err
		}
	}
	c := &Client{config: cfg, beforeCall: beforeCall, base: base, ownedTransport: owned, http: http.Client{
		Transport: transport, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	connected := false
	defer func() {
		if !connected && c.ownedTransport {
			c.http.CloseIdleConnections()
		}
	}()
	var root serviceRoot
	if err := c.get(ctx, &url.URL{Path: rootPath}, &root); err != nil {
		return nil, err
	}
	systems, err := c.verifyServiceRoot(root)
	if err != nil {
		return nil, err
	}
	c.systems = systems
	c.eventService = root.EventService.ID
	if cfg.AuthMode == sessionAuth {
		if err := c.openSession(ctx, root.Links.Sessions.ID); err != nil {
			return nil, err
		}
	}
	connected = true
	return c, nil
}

func (c *Client) verifyServiceRoot(root serviceRoot) (string, error) {
	if !strings.EqualFold(root.UUID, c.config.UUID) {
		return "", &provider.Failure{Kind: provider.Unauthorized}
	}
	systems, err := relativeLink(root.Systems.ID)
	if err != nil || systems.RawQuery != "" {
		return "", invalidResponse()
	}
	return systems.Path, nil
}

func (c *Client) Identity() string { return c.config.Identity() }

func (cfg Config) Identity() string { return provider.Redfish + ":" + cfg.UUID + ":" + cfg.Site }

func ValidUUID(value string) bool {
	return value != zeroUUID && uuid.MatchString(value)
}

func credential(value string, limit int) bool {
	return value != "" && len(value) <= limit && !strings.ContainsAny(value, "\x00\r\n")
}

func newTransport(endpoint *url.URL, ca string, networks siteendpoint.Policy) (*http.Transport, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(ca)) {
			return nil, errors.New("invalid Redfish CA bundle")
		}
		config.RootCAs = roots
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	dial, err := networks.DialContext(endpoint, dialer)
	if errors.Is(err, siteendpoint.ErrOutsidePolicy) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err != nil {
		return nil, err
	}
	return &http.Transport{DialContext: dial, TLSClientConfig: config,
		TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second,
		MaxIdleConnsPerHost: 2, ForceAttemptHTTP2: true}, nil
}

func relativeLink(value string) (*url.URL, error) {
	target, err := parseRedfishLink(value)
	if err != nil || target.IsAbs() || target.Host != "" {
		return nil, invalidResponse()
	}
	return target, nil
}

func parseRedfishLink(value string) (*url.URL, error) {
	target, err := url.Parse(value)
	if err != nil || len(value) > 2048 || target.User != nil ||
		target.Opaque != "" || target.Fragment != "" || strings.Contains(target.EscapedPath(), "%") || target.ForceQuery ||
		!strings.HasPrefix(target.Path, rootPath) || target.Path == rootPath || strings.Contains(target.Path, "\\") {
		return nil, invalidResponse()
	}
	for _, segment := range strings.Split(strings.TrimSuffix(target.Path, "/")[len(rootPath):], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return nil, invalidResponse()
		}
	}
	return target, nil
}

func (c *Client) sameOriginLink(value string) (*url.URL, error) {
	target, err := parseRedfishLink(value)
	if err != nil || strings.ContainsRune(value, '#') {
		return nil, invalidResponse()
	}
	if target.IsAbs() && (target.Scheme != "https" || target.Host == "") {
		return nil, invalidResponse()
	}
	if target.Host != "" && (!strings.EqualFold(target.Hostname(), c.base.Hostname()) || httpsPort(target) != httpsPort(c.base)) {
		return nil, invalidResponse()
	}
	// 请求沿用配置的 HTTPS 地址，并保留查询参数的原始编码。
	return &url.URL{Path: target.Path, RawQuery: target.RawQuery}, nil
}

func httpsPort(target *url.URL) string {
	if port := target.Port(); port != "" {
		return port
	}
	return "443"
}

func invalidResponse() error { return &provider.Failure{Kind: provider.InvalidResponse} }

func (c *Client) get(ctx context.Context, target *url.URL, value any) error {
	_, err := c.getDocument(ctx, target, value)
	return err
}

func (c *Client) getDocument(ctx context.Context, target *url.URL, value any) (string, error) {
	return c.readDocument(ctx, target, value, false)
}

func (c *Client) readDocument(ctx context.Context, target *url.URL, value any, allowAbsent bool) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.ResolveReference(target).String(), nil)
	if err != nil {
		return "", invalidResponse()
	}
	class := RequestIdentity
	if target.Path != rootPath {
		class = RequestInventory
		c.authenticate(request)
	}
	request.Header.Set("Accept", "application/json")
	if err := c.checkBudget(ctx, class); err != nil {
		return "", err
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, siteendpoint.ErrOutsidePolicy) {
			return "", &provider.Failure{Kind: provider.Unauthorized}
		}
		return "", &provider.Failure{Kind: provider.Transient}
	}
	defer func() { _ = response.Body.Close() }()
	if allowAbsent && (response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone) {
		return "", &provider.Failure{Kind: provider.Absent}
	}
	if response.StatusCode != http.StatusOK {
		return "", responseFailure(response)
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return "", invalidResponse()
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDocument+1))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &provider.Failure{Kind: provider.Transient}
	}
	if len(data) > maxDocument || json.Unmarshal(data, value) != nil {
		return "", invalidResponse()
	}
	etags := response.Header.Values("ETag")
	if len(etags) == 1 {
		return etags[0], nil
	}
	return "", nil
}

func responseFailure(response *http.Response) error {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &provider.Failure{Kind: provider.Unauthorized, RemoteAuthorizationDenied: true}
	case http.StatusTooManyRequests:
		return &provider.Failure{Kind: provider.Throttled, RetryAfter: provider.ParseRetryAfter(response.Header.Get("Retry-After"))}
	default:
		if response.StatusCode >= 500 {
			return &provider.Failure{Kind: provider.Transient}
		}
		return invalidResponse()
	}
}
