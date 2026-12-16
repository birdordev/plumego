package delivery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrComposeVersionMismatch 表示 HTTP 200 返回了格式合法但不同的业务版本。
var ErrComposeVersionMismatch = errors.New("unexpected Compose application version")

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
	status, err := checkLoopbackHealth(ctx, out.Upstream, b.Application.HealthPath, b.Application.ReadinessVersion)
	out.Status = status
	out.Healthy = err == nil
	return out, err
}

// CheckComposeVersion 仅查询已登记的回环端口，不接受外部地址或跳转。
func CheckComposeVersion(ctx context.Context, port int, path, version string) error {
	if port < 1024 || port > 65535 || !ValidComposeVersionProbe(path, version) {
		return errors.New("invalid Compose version probe")
	}
	_, err := checkLoopbackHealth(ctx, "127.0.0.1:"+strconv.Itoa(port), path, version)
	return err
}

func ValidComposeReadinessVersion(version string) bool { return versionPattern.MatchString(version) }

func ValidComposeVersionProbe(path, version string) bool {
	return healthPattern.MatchString(path) && !strings.Contains(path, "//") && !strings.Contains(path, "..") && ValidComposeReadinessVersion(version)
}

func checkLoopbackHealth(ctx context.Context, upstream, path, version string) (status int, retErr error) {
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+upstream+path, nil)
	if err != nil {
		return 0, err
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, errors.Join(errors.New("approved loopback health check did not connect"), ctx.Err())
	}
	defer func() { retErr = errors.Join(retErr, res.Body.Close()) }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode, errors.New("application health check did not return success")
	}
	if version != "" {
		body, err := io.ReadAll(io.LimitReader(res.Body, 67))
		actual := strings.TrimSuffix(string(body), "\r\n")
		if actual == string(body) {
			actual = strings.TrimSuffix(actual, "\n")
		}
		if err == nil && res.StatusCode == http.StatusOK && actual != version && versionPattern.MatchString(actual) {
			return res.StatusCode, ErrComposeVersionMismatch
		}
		if err != nil || res.StatusCode != http.StatusOK || actual != version {
			return res.StatusCode, errors.Join(errors.New("application version check failed"), err)
		}
	}
	return res.StatusCode, nil
}
