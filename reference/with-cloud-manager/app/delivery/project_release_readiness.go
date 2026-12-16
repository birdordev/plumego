package delivery

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"time"
)

const projectReadinessVersionHeader = "X-Plumego-Project-Version"

func validProjectReadinessURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || parsed.Scheme != "http" || parsed.User != nil || parsed.Path == "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return false
	}
	addr, err := netip.ParseAddr(parsed.Hostname())
	port, portErr := strconv.ParseUint(parsed.Port(), 10, 16)
	return err == nil && addr.IsLoopback() && addr.Zone() == "" && portErr == nil && port > 0
}

func (n nativeRelease) verifyReadiness(ctx context.Context, previous string) (string, error) {
	invocation, err := n.readyInvocation(ctx, n.unit.SHA256, previous)
	if err != nil || n.ReadinessURL == "" {
		return invocation, err
	}
	if !n.awaitReadiness(ctx, 12*time.Second) {
		return "", errProjectRelease
	}
	current, err := n.service(n.unit.SHA256).state(ctx)
	if err != nil || current.Active != "active" || current.Detail != "running" || current.Invocation != invocation {
		return "", errors.Join(errProjectRelease, err)
	}
	return invocation, nil
}

func (n nativeRelease) awaitReadiness(ctx context.Context, timeout time.Duration) bool {
	var version string
	if n.VersionedReadiness {
		version = n.Version
	}
	return awaitHTTPReadiness(ctx, n.ReadinessURL, version, timeout)
}

func awaitProjectReadiness(ctx context.Context, endpoint string, timeout time.Duration) bool {
	return awaitHTTPReadiness(ctx, endpoint, "", timeout)
}

func awaitHTTPReadiness(ctx context.Context, endpoint, version string, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := net.Dialer{Timeout: time.Second}
	transport := &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return false
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return false
		}
		res, err := client.Do(req)
		if err == nil {
			if err := res.Body.Close(); err == nil && res.StatusCode >= 200 && res.StatusCode < 300 &&
				(version == "" || slices.Equal(res.Header.Values(projectReadinessVersionHeader), []string{version})) {
				return ctx.Err() == nil
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}
