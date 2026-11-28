package publiccloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"with-cloud-manager/internal/provider"
)

var cloudConsoleToken = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{16,}$`)

func (c *Client) OpenNoVNC(ctx context.Context, scope provider.Scope, id, proxyURL string) (*url.URL, error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return nil, err
	}
	proxy, err := ParseConsoleProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	observed, err := c.Observe(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	active := strings.EqualFold(observed.Status, "running")
	if c.name == provider.HuaweiECS {
		active = observed.Status == "ACTIVE"
	}
	if !active {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	switch c.name {
	case provider.TencentCVM:
		return c.tencentConsole(ctx, scope.Region, id, proxy)
	case provider.AlibabaECS:
		return c.alibabaConsole(ctx, scope.Region, id, proxy)
	case provider.HuaweiECS:
		return c.huaweiConsole(ctx, scope.Region, id, proxy)
	default:
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
}

func ParseConsoleProxyURL(raw string) (*url.URL, error) {
	proxy, err := url.Parse(raw)
	if err != nil || proxy.Scheme != "https" || proxy.Hostname() == "" || proxy.Path == "" ||
		proxy.Path == "/" || path.Clean(proxy.Path) != strings.TrimSuffix(proxy.Path, "/") ||
		proxy.ForceQuery || proxy.RawQuery != "" || !cleanConsoleURL(proxy, raw) {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	return proxy, nil
}

func (c *Client) tencentConsole(ctx context.Context, region, id string, proxy *url.URL) (*url.URL, error) {
	payload, err := json.Marshal(struct{ InstanceId string }{id})
	if err != nil {
		return nil, err
	}
	var result struct{ InstanceVncUrl string }
	if err := c.tencent(ctx, "cvm", region, "DescribeInstanceVncUrl", "2017-03-12", payload, &result); err != nil {
		return nil, err
	}
	return signedConsoleTarget(proxy, result.InstanceVncUrl, true)
}

func (c *Client) alibabaConsole(ctx context.Context, region, id string, proxy *url.URL) (*url.URL, error) {
	args := url.Values{"InstanceId": {id}, "RegionId": {region}}
	var result struct{ VncUrl, Code string }
	if err := c.alibaba(ctx, "ecs."+region+".aliyuncs.com", "DescribeInstanceVncUrl", "2014-05-26", args, &result); err != nil {
		return nil, err
	}
	if result.Code != "" {
		return nil, c.codeFailure(result.Code)
	}
	return signedConsoleTarget(proxy, result.VncUrl, false)
}

func (c *Client) huaweiConsole(ctx context.Context, region, id string, proxy *url.URL) (*url.URL, error) {
	endpoint := url.URL{Scheme: "https", Host: "ecs." + region + ".myhuaweicloud.com",
		Path: "/v1/" + c.profile.ProjectID + "/cloudservers/" + id + "/remote_console"}
	const payload = `{"remote_console":{"type":"novnc","protocol":"vnc"}}`
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(payload))
	if err != nil {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Auth-Token", c.profile.IAMToken)
	var result struct {
		Remote struct {
			Type, Protocol, URL string
		} `json:"remote_console"`
	}
	if err := c.request(request, &result); err != nil {
		return nil, err
	}
	if result.Remote.Type != "novnc" || result.Remote.Protocol != "vnc" {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return huaweiConsoleTarget(proxy, result.Remote.URL)
}

func signedConsoleTarget(proxy *url.URL, encoded string, tencent bool) (*url.URL, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(encoded) > 8192 {
		return nil, invalid
	}
	raw, err := url.PathUnescape(encoded)
	if err != nil {
		return nil, invalid
	}
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "wss" || target.Host != proxy.Host || target.Path != proxy.Path || !cleanConsoleURL(target, raw) {
		return nil, invalid
	}
	// Internal parameters of the issued address may keep a raw Base64 plus sign.
	query, err := url.ParseQuery(strings.ReplaceAll(target.RawQuery, "+", "%2B"))
	if err != nil {
		return nil, invalid
	}
	for name, values := range query {
		if len(values) != 1 {
			return nil, invalid
		}
		switch name {
		case "s":
		case "password":
			if !tencent || values[0] != "" {
				return nil, invalid
			}
		case "isWindows", "isUbuntu":
			if !tencent || (values[0] != "true" && values[0] != "false") {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
	}
	return boundConsoleToken(proxy, "s", query)
}

func huaweiConsoleTarget(proxy *url.URL, raw string) (*url.URL, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(raw) > 4096 {
		return nil, invalid
	}
	viewer, err := url.Parse(raw)
	if err != nil || viewer.Scheme != "https" || viewer.Host != proxy.Host ||
		path.Dir(viewer.Path) != path.Dir(strings.TrimSuffix(proxy.Path, "/")) ||
		(path.Base(viewer.Path) != "vnc_auto.html" && path.Base(viewer.Path) != "vnc_lite.html") || !cleanConsoleURL(viewer, raw) {
		return nil, invalid
	}
	query, err := url.ParseQuery(viewer.RawQuery)
	if err != nil {
		return nil, invalid
	}
	for name, values := range query {
		if len(values) != 1 || (name != "token" && name != "lang" && name != "tLength") {
			return nil, invalid
		}
	}
	return boundConsoleToken(proxy, "token", query)
}

func cleanConsoleURL(parsed *url.URL, raw string) bool {
	return parsed.User == nil && parsed.Opaque == "" && parsed.RawPath == "" && !strings.Contains(raw, "#")
}

func boundConsoleToken(proxy *url.URL, name string, query url.Values) (*url.URL, error) {
	secret := query.Get(name)
	if !cloudConsoleToken.MatchString(secret) || len(secret) > 2048 {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	result := *proxy
	result.RawQuery = url.Values{name: {secret}}.Encode()
	return &result, nil
}
