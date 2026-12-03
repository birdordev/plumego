package redfish

import (
	"net/http"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func observationNotBefore(response *http.Response) time.Time {
	delay := provider.ParseRetryAfter(strings.TrimSpace(response.Header.Get("Retry-After")))
	if delay <= 0 {
		return time.Time{}
	}
	return time.Now().Add(min(delay, 24*time.Hour))
}
