package redfish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"

	"with-cloud-manager/internal/provider"
)

var ErrSubscriptionRejected = errors.New("event subscription request rejected by the BMC")
var ErrSubscriptionNotSent = errors.New("event subscription request blocked before transmission")
var subscriptionBearer = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

// PrepareCreate 校验发往 BMC 的配置，调用返回函数才派发创建。
func (s EventSubscriptions) PrepareCreate(destination, token string) (func(context.Context, func(context.Context) error) (string, error), error) {
	if !s.client.config.AllowEventSubscriptions || !s.enabled {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	target, err := url.Parse(destination)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil ||
		target.Path == "" || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" ||
		len(token) > 4096 || !subscriptionBearer.MatchString(token) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	payload, err := json.Marshal(struct {
		Destination       string
		Context           string
		Protocol          string
		EventFormatType   string
		VerifyCertificate bool
		HttpHeaders       []map[string]string
	}{Destination: destination, Context: s.client.Identity(), Protocol: "Redfish", EventFormatType: "Event",
		VerifyCertificate: true, HttpHeaders: []map[string]string{{"Authorization": "Bearer " + token}}})
	if err != nil {
		return nil, invalidResponse()
	}
	return func(ctx context.Context, authorize func(context.Context) error) (string, error) {
		response, err := s.send(ctx, http.MethodPost, s.collection, payload, "", authorize)
		if err != nil {
			return "", err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusCreated || len(response.Header.Values("Location")) != 1 {
			return "", subscriptionMutationFailure(response)
		}
		member, err := s.member(response.Header.Get("Location"))
		if err != nil {
			return "", &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		confirmed, err := s.Confirm(ctx, member.Path, destination)
		if err != nil || !confirmed {
			return "", &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return member.Path, nil
	}, nil
}

// PrepareDelete 复核本站点订阅资源及强 ETag。
func (s EventSubscriptions) PrepareDelete(ctx context.Context, path, destination string) (func(context.Context, func(context.Context) error) error, error) {
	if !s.client.config.AllowEventSubscriptions {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	member, err := s.member(path)
	if err != nil {
		return nil, err
	}
	doc, etag, err := s.read(ctx, member)
	if err != nil {
		return nil, err
	}
	if !doc.matches(s.client.Identity(), destination) || !strongETag.MatchString(etag) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return func(ctx context.Context, authorize func(context.Context) error) error {
		response, err := s.send(ctx, http.MethodDelete, member, nil, etag, authorize)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		switch response.StatusCode {
		case http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusGone:
			return nil
		default:
			return subscriptionMutationFailure(response)
		}
	}, nil
}

func (s EventSubscriptions) send(ctx context.Context, method string, target *url.URL, payload []byte, etag string,
	authorize func(context.Context) error) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, s.client.base.ResolveReference(target).String(), bytes.NewReader(payload))
	if err != nil {
		return nil, ErrSubscriptionRejected
	}
	request.GetBody = nil
	s.client.authenticate(request)
	request.Header.Set("OData-Version", "4.0")
	if len(payload) != 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		request.Header.Set("If-Match", etag)
	}
	if authorize == nil {
		return nil, ErrSubscriptionNotSent
	}
	if err := authorize(request.Context()); err != nil {
		return nil, errors.Join(ErrSubscriptionNotSent, err)
	}
	if err := request.Context().Err(); err != nil {
		return nil, errors.Join(ErrSubscriptionNotSent, err)
	}
	response, err := s.client.http.Do(request)
	if err != nil {
		return nil, &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return response, nil
}

func subscriptionMutationFailure(response *http.Response) error {
	switch response.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed,
		http.StatusPreconditionFailed, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return ErrSubscriptionRejected
	default:
		return &provider.Failure{Kind: provider.OutcomeUnknown}
	}
}
