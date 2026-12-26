package accesslog

import (
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	internaltransport "github.com/birdordev/plumego/internal/httputil"
	"github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/middleware"
	internaltelemetry "github.com/birdordev/plumego/middleware/internal/telemetry"
)

// ErrNilLogger is returned when access logging is configured without a logger.
var ErrNilLogger = errors.New("accesslog: logger cannot be nil")

// Config controls access-log middleware behavior.
type Config struct {
	Logger log.StructuredLogger
}

// Middleware is the canonical access-log middleware constructor.
func Middleware(config Config) (middleware.Middleware, error) {
	return MiddlewareWithClientIP(config, internaltransport.ClientIP)
}

// MiddlewareWithClientIP logs the direct peer when resolve is nil.
func MiddlewareWithClientIP(config Config, resolve func(*http.Request) string) (middleware.Middleware, error) {
	if resolve == nil {
		resolve = internaltransport.DirectClientIP
	}
	if config.Logger == nil {
		return nil, ErrNilLogger
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			internaltelemetry.WithObserver(next, w, r, func(metricsData internaltelemetry.RequestMetrics, recorder *internaltelemetry.ResponseRecorder, r *http.Request) {
				routeName := contract.RequestContextFromContext(r.Context()).RouteName
				clientIP := resolve(r)
				spanID := recorder.Header().Get(internaltelemetry.SpanIDHeader)
				if spanID == "" {
					spanID = contract.TraceSpanIDFromContext(r.Context())
				}
				config.Logger.Info("request completed", accessLogFields(metricsData, routeName, clientIP, spanID))
			})
		})
	}, nil
}

// accessLogFields reserves space for the eight common fields and optional
// route and span metadata. The logger may retain the returned map.
func accessLogFields(m internaltelemetry.RequestMetrics, routeName, clientIP, spanID string) log.Fields {
	size := 8
	if m.Route != "" || routeName != "" || spanID != "" {
		size = 11
	}
	fields := make(log.Fields, size)
	fields["method"] = internaltransport.LogString(m.Method)
	fields["path"] = internaltransport.LogString(m.Path)
	fields["request_id"] = internaltransport.LogString(m.RequestID)
	fields["status"] = m.Status
	fields["duration"] = m.Duration.String()
	fields["bytes"] = m.Bytes
	fields["user_agent"] = internaltransport.LogString(m.UserAgent)
	fields["client_ip"] = internaltransport.LogString(clientIP)
	if m.Route != "" {
		fields["route"] = internaltransport.LogString(m.Route)
	}
	if routeName != "" {
		fields["route_name"] = internaltransport.LogString(routeName)
	}
	if spanID != "" {
		fields["span_id"] = internaltransport.LogString(spanID)
	}
	return internaltelemetry.RedactOwnedFields(fields)
}
