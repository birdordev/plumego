package ticketbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"with-cloud-manager/app/clients/projecthttp"
)

type endpoint struct {
	base      *url.URL
	token     string
	transport http.RoundTripper
}

func newEndpoint(address, token string, transport http.RoundTripper) (endpoint, error) {
	base, err := projecthttp.BaseURL(address)
	if err != nil || base.Scheme != "https" || !projecthttp.ValidToken(token) {
		return endpoint{}, ErrConfig
	}
	return endpoint{base: base, token: token, transport: transport}, nil
}

func (e endpoint) call(ctx context.Context, method string, target *url.URL, body []byte, result any) error {
	var response bytes.Buffer
	err := projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: method,
		Status: http.StatusOK, Body: body, ResponseLimit: 64 << 10}, e.token, nil, &response, e.transport)
	var status *projecthttp.StatusError
	if errors.As(err, &status) && status.Status == http.StatusConflict {
		return ErrConflict
	}
	if err != nil || result != nil && json.Unmarshal(response.Bytes(), result) != nil {
		return ErrUpstream
	}
	return nil
}
