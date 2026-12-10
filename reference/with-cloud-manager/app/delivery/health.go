package delivery

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

type Health struct {
	Application string    `json:"application"`
	Version     string    `json:"version"`
	Upstream    string    `json:"upstream"`
	Healthy     bool      `json:"healthy"`
	Status      int       `json:"status,omitempty"`
	CheckedAt   time.Time `json:"checked_at"`
}

func CheckHealth(ctx context.Context, b ComposeBundle) (Health, error) {
	out := Health{Application: b.Application.Name, Version: b.Application.Version,
		Upstream: "127.0.0.1:" + strconv.Itoa(b.Target.Port), CheckedAt: time.Now().UTC()}
	if err := b.Application.Validate(); err != nil {
		return out, err
	}
	if err := b.Target.Validate(); err != nil {
		return out, err
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+out.Upstream+b.Application.HealthPath, nil)
	if err != nil {
		return out, err
	}
	res, err := client.Do(req)
	if err != nil {
		return out, errors.New("approved loopback health check did not connect")
	}
	defer func() { _ = res.Body.Close() }()
	out.Status = res.StatusCode
	out.Healthy = out.Status >= 200 && out.Status < 300
	if !out.Healthy {
		return out, errors.New("application health check did not return success")
	}
	return out, nil
}
