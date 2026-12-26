package telemetry

import (
	"net/http"
	"strings"
	"time"

	internaltransport "github.com/birdordev/plumego/internal/httputil"
	"github.com/birdordev/plumego/middleware/requestid"
)

const sensitiveFieldMask = "***"

// SpanIDHeader is the canonical response header for span correlation.
const SpanIDHeader = "X-Span-ID"

func MiddlewareLogFields(r *http.Request, status int, duration time.Duration) map[string]any {
	fields := map[string]any{
		"method":     "",
		"path":       "",
		"status":     status,
		"duration":   duration.String(),
		"request_id": "",
	}
	if r == nil {
		return fields
	}
	fields["method"] = internaltransport.LogString(r.Method)
	if r.URL != nil {
		fields["path"] = internaltransport.LogString(r.URL.Path)
	}
	fields["request_id"] = internaltransport.LogString(requestid.RequestIDFromRequest(r))
	return fields
}

func RedactFields(fields map[string]any, extraSensitiveKeys ...string) map[string]any {
	return redactFields(fields, false, extraSensitiveKeys)
}

// RedactOwnedFields redacts an exclusively owned top-level map.
func RedactOwnedFields(fields map[string]any) map[string]any {
	return redactFields(fields, true, nil)
}

func redactFields(fields map[string]any, owned bool, extraSensitiveKeys []string) map[string]any {
	if fields == nil {
		return nil
	}

	sensitiveKeys := []string{
		"token", "secret", "signature", "password",
		"authorization", "cookie", "api_key", "api-key", "apikey",
	}
	for _, key := range extraSensitiveKeys {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		sensitiveKeys = append(sensitiveKeys, key)
	}

	out := fields
	if !owned {
		out = make(map[string]any, len(fields))
	}
	for k, v := range fields {
		if isSensitiveKey(k, sensitiveKeys) {
			out[k] = sensitiveFieldMask
			continue
		}
		if owned {
			switch v.(type) {
			case map[string]any, []any, http.Header, map[string]string:
			default:
				continue
			}
		}
		out[k] = redactValue(v, sensitiveKeys)
	}
	return out
}

func redactValue(v any, sensitiveKeys []string) any {
	switch value := v.(type) {
	case http.Header:
		out := value.Clone()
		for k := range out {
			if isSensitiveKey(k, sensitiveKeys) {
				out[k] = []string{sensitiveFieldMask}
			}
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(value))
		for k, v := range value {
			if isSensitiveKey(k, sensitiveKeys) {
				v = sensitiveFieldMask
			}
			out[k] = v
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, nested := range value {
			if isSensitiveKey(k, sensitiveKeys) {
				out[k] = sensitiveFieldMask
				continue
			}
			out[k] = redactValue(nested, sensitiveKeys)
		}
		return out
	case []any:
		items := make([]any, len(value))
		for i, item := range value {
			items[i] = redactValue(item, sensitiveKeys)
		}
		return items
	default:
		return value
	}
}

func isSensitiveKey(key string, sensitiveKeys []string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return false
	}
	for _, sensitive := range sensitiveKeys {
		if strings.Contains(normalized, sensitive) {
			return true
		}
	}
	return false
}
