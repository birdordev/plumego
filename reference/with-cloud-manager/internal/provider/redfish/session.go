package redfish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/siteendpoint"
)

const sessionAuth = "session"
const tokenHeader = "X-Auth-Token"

type RequestClass uint8

const (
	RequestIdentity RequestClass = iota
	RequestInventory
	RequestLogin
	RequestCleanup
)

func (c *Client) checkBudget(ctx context.Context, class RequestClass) error {
	if c.beforeCall == nil {
		return nil
	}
	return c.beforeCall(ctx, class)
}

type bmcSession struct {
	resource *url.URL
	token    string
}

func (c *Client) authenticate(request *http.Request) {
	if c.config.AuthMode != sessionAuth {
		request.SetBasicAuth(c.config.User, c.config.Password)
	} else if session := c.session.Load(); session != nil {
		request.Header.Set(tokenHeader, session.token)
	}
}

func (c *Client) openSession(ctx context.Context, link string) error {
	collection, err := c.sameOriginLink(link)
	if err != nil || collection.RawQuery != "" || !strings.HasSuffix(strings.TrimSuffix(collection.Path, "/"), "/Sessions") {
		return invalidResponse()
	}
	payload, err := json.Marshal(struct{ UserName, Password string }{c.config.User, c.config.Password})
	if err != nil {
		return invalidResponse()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.ResolveReference(collection).String(), bytes.NewReader(payload))
	if err != nil {
		return invalidResponse()
	}
	request.GetBody = nil
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("OData-Version", "4.0")
	// 同一次连接的第二次身份请求可等待一轮完整的共享额度间隔。
	budget, cancel := context.WithTimeout(ctx, 61*time.Second)
	err = c.checkBudget(budget, RequestLogin)
	cancel()
	if err != nil {
		return err
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, siteendpoint.ErrOutsidePolicy) {
			return &provider.Failure{Kind: provider.Unauthorized}
		}
		return &provider.Failure{Kind: provider.Transient}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusCreated {
		return responseFailure(response)
	}
	tokens, locations := response.Header.Values(tokenHeader), response.Header.Values("Location")
	if len(tokens) != 1 || !validSessionToken(tokens[0]) || len(locations) != 1 {
		return invalidResponse()
	}
	resource, err := c.sameOriginLink(locations[0])
	if err != nil || resource.RawQuery != "" {
		return invalidResponse()
	}
	id, child := strings.CutPrefix(strings.TrimSuffix(resource.Path, "/"), strings.TrimSuffix(collection.Path, "/")+"/")
	if !child || id == "" || strings.Contains(id, "/") {
		return invalidResponse()
	}
	c.session.Store(&bmcSession{resource: resource, token: tokens[0]})
	return nil
}

func validSessionToken(token string) bool {
	return token != "" && len(token) <= 4096 && !strings.ContainsFunc(token, func(r rune) bool {
		return r <= ' ' || r >= 0x7f || r == ','
	})
}

// Close 即使在任务取消后，也会有界地释放本客户端创建的会话。
func (c *Client) Close(parent context.Context) error {
	if c.ownedTransport {
		defer c.http.CloseIdleConnections()
	}
	session := c.session.Swap(nil)
	if session == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.base.ResolveReference(session.resource).String(), nil)
	if err != nil {
		return invalidResponse()
	}
	request.Header.Set(tokenHeader, session.token)
	request.Header.Set("OData-Version", "4.0")
	if err := c.checkBudget(ctx, RequestCleanup); err != nil {
		return err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return &provider.Failure{Kind: provider.Transient}
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusGone:
		return nil
	default:
		return responseFailure(response)
	}
}
