package localruntime

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const diagnosticTimelineRoute = connectorRoute + "/diagnostics"
const diagnosticTimelineLimit = 50
const diagnosticTimelineRetention = 7 * 24 * time.Hour

type DiagnosticTimelineEvent struct {
	At      time.Time `json:"at"`
	Source  string    `json:"source"`
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	Context string    `json:"context"`
	Code    string    `json:"code"`
	State   string    `json:"state"`
}

type DiagnosticTimelinePage struct {
	AsOf   time.Time                 `json:"as_of"`
	Status string                    `json:"connector_status"`
	Items  []DiagnosticTimelineEvent `json:"items"`
	Next   string                    `json:"next,omitempty"`
}

type diagnosticCursor struct {
	AsOf        time.Time `json:"as_of"`
	At          time.Time `json:"at"`
	Source      string    `json:"source"`
	ID          string    `json:"id"`
	Fingerprint string    `json:"fingerprint"`
}

func validDiagnosticSource(source string) bool {
	switch source {
	case "connector", "host", "fleet", "container", "pod", "website", "certificate", "protection", "archive", "operation", "alert":
		return true
	default:
		return false
	}
}

func diagnosticWindow(window string) time.Duration {
	switch window {
	case "1h":
		return time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return diagnosticTimelineRetention
	default:
		return 0
	}
}

func decodeDiagnosticCursor(raw, fingerprint string, window time.Duration, now time.Time) (diagnosticCursor, error) {
	if raw == "" {
		return diagnosticCursor{AsOf: now, Fingerprint: fingerprint}, nil
	}
	var cursor diagnosticCursor
	if len(raw) > 2048 {
		return cursor, ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.Fingerprint != fingerprint ||
		cursor.ID == "" || !validDiagnosticSource(cursor.Source) || cursor.AsOf.After(now) ||
		cursor.AsOf.Before(now.Add(-diagnosticTimelineRetention)) ||
		cursor.At.Before(cursor.AsOf.Add(-window)) || cursor.At.After(cursor.AsOf) {
		return diagnosticCursor{}, ErrInvalid
	}
	return cursor, nil
}

type diagnosticQuery struct {
	window, source, trafficSite, hostResource, certificateSource, schedule, archive, after string
}

func (q diagnosticQuery) validScope() bool {
	if q.source != "" && !validDiagnosticSource(q.source) {
		return false
	}
	filters := 0
	for _, value := range []string{q.schedule, q.archive, q.certificateSource, q.trafficSite, q.hostResource} {
		if value != "" {
			filters++
		}
	}
	if filters > 1 {
		return false
	}
	matches := func(source string) bool {
		return q.source == "" || q.source == source || q.source == "alert"
	}
	switch {
	case q.archive != "":
		return matches("archive") && validArchiveResource(q.archive)
	case q.schedule != "":
		return matches("protection") && protectionScheduleName.MatchString(q.schedule)
	case q.certificateSource != "":
		return matches("certificate") && websiteCertificateSourceName.MatchString(q.certificateSource)
	case q.trafficSite != "":
		return matches("website") && validLabel.MatchString(q.trafficSite)
	case q.hostResource != "":
		return (matches("host") || q.source == "operation") && validAssetID.MatchString(q.hostResource) && !strings.Contains(q.hostResource, "/")
	default:
		return true
	}
}

func (s Store) diagnostics(ctx context.Context, token string, scope identity.Scope, id string, query diagnosticQuery) (DiagnosticTimelinePage, error) {
	result := DiagnosticTimelinePage{Items: make([]DiagnosticTimelineEvent, 0, diagnosticTimelineLimit)}
	window, source, trafficSite, host := query.window, query.source, query.trafficSite, query.hostResource
	cert := query.certificateSource
	span := diagnosticWindow(window)
	if span == 0 || !query.validScope() {
		return result, ErrInvalid
	}
	filterKey := scope.Tenant + "\x00" + scope.Project + "\x00" + id + "\x00" + window + "\x00" + source
	if trafficSite != "" {
		filterKey += "\x00" + trafficSite
	}
	if host != "" {
		filterKey += "\x00host\x00" + host
	}
	if cert != "" {
		filterKey += "\x00certificate\x00" + cert
	}
	if query.schedule != "" {
		filterKey += "\x00protection\x00" + query.schedule
	}
	if query.archive != "" {
		filterKey += "\x00archive\x00" + query.archive
	}
	fingerprint := digest([]byte(filterKey))
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (resultErr error) {
		connector, err := readConnector(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp()`).Scan(&now); err != nil {
			return err
		}
		cursor, err := decodeDiagnosticCursor(query.after, fingerprint, span, now.UTC())
		if err != nil {
			return err
		}
		result.AsOf, result.Status = cursor.AsOf, connector.Status
		var afterAt *time.Time
		if !cursor.At.IsZero() {
			afterAt = &cursor.At
		}
		rows, err := tx.QueryContext(ctx, migrations.LocalDiagnosticTimeline(), scope.Tenant, scope.Project, id,
			cursor.AsOf.Add(-span), cursor.AsOf, afterAt, cursor.Source, cursor.ID, source, trafficSite, host, cert, query.schedule, query.archive)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
		for rows.Next() {
			if len(result.Items) == diagnosticTimelineLimit {
				last := result.Items[len(result.Items)-1]
				cursor.At, cursor.Source, cursor.ID = last.At, last.Source, last.ID
				raw, err := json.Marshal(cursor)
				if err != nil {
					return err
				}
				result.Next = base64.RawURLEncoding.EncodeToString(raw)
				break
			}
			var event DiagnosticTimelineEvent
			if err := rows.Scan(&event.At, &event.Source, &event.ID, &event.Subject, &event.Context, &event.Code, &event.State); err != nil {
				return err
			}
			event.At = event.At.UTC()
			result.Items = append(result.Items, event)
		}
		return rows.Err()
	})
	return result, err
}

func readDiagnostics(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if r.ContentLength != 0 || err != nil {
		return nil, ErrInvalid
	}
	for name, items := range values {
		switch name {
		case "window", "source", "traffic_site", "host_resource", "certificate_source", "protection_schedule", "archive_resource", "after":
		default:
			return nil, ErrInvalid
		}
		if len(items) != 1 || items[0] == "" {
			return nil, ErrInvalid
		}
	}
	window := values.Get("window")
	if window == "" {
		window = "24h"
	}
	return store.diagnostics(ctx, req.token, req.scope, req.id, diagnosticQuery{
		archive: values.Get("archive_resource"), schedule: values.Get("protection_schedule"), window: window, source: values.Get("source"), trafficSite: values.Get("traffic_site"),
		certificateSource: values.Get("certificate_source"), hostResource: values.Get("host_resource"), after: values.Get("after"),
	})
}
