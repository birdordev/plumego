package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

type WebsiteTrafficSite struct {
	ID          string     `json:"id"`
	Format      string     `json:"format"`
	CursorReady bool       `json:"cursor_ready"`
	HealthAt    *time.Time `json:"health_at,omitempty"`
	Health      string     `json:"health_status"`
	LastSeen    time.Time  `json:"last_seen_at"`
	Gaps        int64      `json:"gaps"`
	Dropped     int64      `json:"dropped"`
}

type WebsiteTrafficSites struct {
	Items []WebsiteTrafficSite `json:"items"`
}

type WebsiteTrafficQuantiles struct {
	P50MS       int64 `json:"p50_ms,omitempty"`
	P95MS       int64 `json:"p95_ms,omitempty"`
	P50Overflow bool  `json:"p50_overflow,omitempty"`
	P95Overflow bool  `json:"p95_overflow,omitempty"`
}

type WebsiteTrafficPoint struct {
	At time.Time `json:"at"`
	WebsiteTrafficCounts
	WebsiteTrafficQuantiles
}

type WebsiteTrafficRoute struct {
	Name          string `json:"name"`
	Requests      int64  `json:"requests"`
	ClientErrors  int64  `json:"client_errors"`
	GatewayBlocks int64  `json:"gateway_blocks,omitempty"`
	ServerErrors  int64  `json:"server_errors"`
}

type WebsiteTrafficHistory struct {
	Site         WebsiteTrafficSite        `json:"site"`
	Route        string                    `json:"route,omitempty"`
	Step         int                       `json:"step_seconds"`
	Total        WebsiteTrafficCounts      `json:"total"`
	Latency      WebsiteTrafficQuantiles   `json:"latency"`
	Items        []WebsiteTrafficPoint     `json:"items"`
	Routes       []WebsiteTrafficRoute     `json:"routes"`
	GatewayRules *WebsiteGatewayRuleReport `json:"gateway_rules,omitempty"`
}

const websiteTrafficSiteFields = `site_id,format,last_seen_at,gaps,dropped,health_at,
	CASE WHEN health_at IS NULL THEN 'pending'
	     WHEN health_at<statement_timestamp()-interval '2 minutes' THEN 'stale'
	     WHEN unavailable_since IS NOT NULL THEN 'unavailable' ELSE 'current' END,revision>0`

func scanTrafficSite(row interface{ Scan(...any) error }, site *WebsiteTrafficSite) error {
	return row.Scan(&site.ID, &site.Format, &site.LastSeen, &site.Gaps, &site.Dropped, &site.HealthAt, &site.Health, &site.CursorReady)
}

func (s Store) ListWebsiteTraffic(ctx context.Context, token string, scope identity.Scope, connector string) (WebsiteTrafficSites, error) {
	result := WebsiteTrafficSites{Items: []WebsiteTrafficSite{}}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+websiteTrafficSiteFields+` FROM cmp_local_website_traffic_sources`+
			operationScope+` ORDER BY site_id LIMIT $4`, scope.Tenant, scope.Project, connector, maxTrafficSites)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var item WebsiteTrafficSite
			if err := scanTrafficSite(rows, &item); err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		return rows.Err()
	})
	return result, err
}

func (s Store) WebsiteTrafficHistory(ctx context.Context, token string, scope identity.Scope, connector, site, window string) (WebsiteTrafficHistory, error) {
	return s.websiteTrafficHistory(ctx, token, scope, connector, site, window, "")
}

func (s Store) websiteTrafficHistory(ctx context.Context, token string, scope identity.Scope, connector, site, window, route string) (WebsiteTrafficHistory, error) {
	span, step, days := websiteTrafficWindow(window)
	result := WebsiteTrafficHistory{Step: step, Route: route, Items: []WebsiteTrafficPoint{}, Routes: []WebsiteTrafficRoute{}}
	if span == 0 || !validLabel.MatchString(site) || route != "" && !validLabel.MatchString(route) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		err := scanTrafficSite(tx.QueryRowContext(ctx, `SELECT `+websiteTrafficSiteFields+` FROM cmp_local_website_traffic_sources`+
			websiteTrafficScope, scope.Tenant, scope.Project, connector, site), &result.Site)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		args := []any{scope.Tenant, scope.Project, connector, site}
		if days > 0 {
			bound := append(args, days)
			if err := readWebsiteTrafficPoints(ctx, tx, migrations.LocalWebsiteTrafficDailyHistory(), append(bound, route), &result); err != nil {
				return err
			}
			for i := range result.Items {
				result.Items[i].At = result.Items[i].At.UTC()
			}
			if err := readWebsiteTrafficRoutes(ctx, tx, migrations.LocalWebsiteTrafficDailyRoutes(), bound, &result); err != nil {
				return err
			}
			if route != "" {
				return nil
			}
			return readWebsiteGatewayRules(ctx, tx, bound, true, &result)
		}
		bound := append(args, int(span.Seconds()))
		if err := readWebsiteTrafficPoints(ctx, tx, migrations.LocalWebsiteTrafficHistory(), append(bound, step, route), &result); err != nil {
			return err
		}
		if err := readWebsiteTrafficRoutes(ctx, tx, websiteTrafficMinuteRoutes, bound, &result); err != nil {
			return err
		}
		if route != "" {
			return nil
		}
		return readWebsiteGatewayRules(ctx, tx, bound, false, &result)
	})
	return result, err
}

func readWebsiteTrafficPoints(ctx context.Context, tx *sql.Tx, query string, args []any, result *WebsiteTrafficHistory) (retErr error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	var aggregate [len(latencyLimits) + 1]int64
	for rows.Next() {
		var item WebsiteTrafficPoint
		var raw []byte
		if err := rows.Scan(&item.At, &item.Requests, &item.BytesIn, &item.BytesOut, &item.PageViews,
			&item.Redirects, &item.ClientErrors, &item.ServerErrors, &item.SlowRequests, &item.GatewayBlocks, &raw); err != nil {
			return err
		}
		var latency [len(latencyLimits) + 1]int64
		if err := json.Unmarshal(raw, &latency); err != nil {
			return err
		}
		for i, n := range latency {
			aggregate[i] += n
		}
		item.WebsiteTrafficQuantiles = trafficQuantiles(item.Requests, latency)
		result.Total.add(item.WebsiteTrafficCounts)
		result.Items = append(result.Items, item)
	}
	result.Latency = trafficQuantiles(result.Total.Requests, aggregate)
	return rows.Err()
}

const websiteTrafficMinuteRoutes = `SELECT route,SUM(requests)::bigint,SUM(client_errors)::bigint,SUM(server_errors)::bigint,SUM(gateway_blocks)::bigint
		FROM cmp_local_website_traffic_minutes` + websiteTrafficScope + `
		AND minute>=transaction_timestamp()-$5::bigint * INTERVAL '1 second'
		GROUP BY route ORDER BY SUM(requests) DESC, route LIMIT 20`

func readWebsiteTrafficRoutes(ctx context.Context, tx *sql.Tx, query string, args []any, result *WebsiteTrafficHistory) (retErr error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		var route WebsiteTrafficRoute
		if err := rows.Scan(&route.Name, &route.Requests, &route.ClientErrors, &route.ServerErrors, &route.GatewayBlocks); err != nil {
			return err
		}
		result.Routes = append(result.Routes, route)
	}
	return rows.Err()
}

func (sum *WebsiteTrafficCounts) add(value WebsiteTrafficCounts) {
	sum.Requests += value.Requests
	sum.BytesIn += value.BytesIn
	sum.BytesOut += value.BytesOut
	sum.PageViews += value.PageViews
	sum.Redirects += value.Redirects
	sum.ClientErrors += value.ClientErrors
	sum.GatewayBlocks += value.GatewayBlocks
	sum.ServerErrors += value.ServerErrors
	sum.SlowRequests += value.SlowRequests
}

func trafficQuantiles(requests int64, histogram [len(latencyLimits) + 1]int64) WebsiteTrafficQuantiles {
	if requests == 0 {
		return WebsiteTrafficQuantiles{}
	}
	find := func(rank int64) (int64, bool) {
		for i, limit := range latencyLimits {
			rank -= histogram[i]
			if rank <= 0 {
				return limit, false
			}
		}
		return latencyLimits[len(latencyLimits)-1], true
	}
	p50, p50Overflow := find(requests - requests/2)
	p95, p95Overflow := find(requests - requests/20)
	return WebsiteTrafficQuantiles{P50MS: p50, P95MS: p95, P50Overflow: p50Overflow, P95Overflow: p95Overflow}
}
