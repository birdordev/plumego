package awsec2

import (
	"context"
	"net/http"
)

type guardedHTTPClient struct {
	base     *http.Client
	parent   context.Context
	check    func(context.Context, bool) error
	identity bool
}

func (c guardedHTTPClient) Do(req *http.Request) (*http.Response, error) {
	// SDK 中合并并发凭据加载的上下文可能省略父任务的取消。
	if req.Context().Done() == nil {
		req = req.WithContext(c.parent)
	}
	if err := c.check(req.Context(), c.identity); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &readBudgetFailure{cause: err}
	}
	return c.base.Do(req)
}

type readBudgetFailure struct {
	cause error
}

func (e *readBudgetFailure) Error() string { return "AWS read request was deferred or rejected" }

func (e *readBudgetFailure) Unwrap() error { return e.cause }

func (e *readBudgetFailure) RetryableError() bool { return false }
