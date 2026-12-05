package publiccloud

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) PrepareCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate) (func(context.Context) (provider.CacheBackupReceipt, error), error) {
	if !c.profile.AllowCacheBackup || c.beforeWrite == nil {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if c.name == provider.AlibabaECS {
		return c.prepareAlibabaCacheBackup(ctx, scope, target)
	}
	prepare := c.prepareHuaweiCacheBackup
	if c.name == provider.TencentCVM {
		prepare = c.prepareTencentCacheBackup
	}
	send, err := prepare(ctx, scope, target)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (provider.CacheBackupReceipt, error) {
		id, err := send(ctx)
		return provider.CacheBackupReceipt{RequestID: id}, err
	}, nil
}

func (c *Client) prepareHuaweiCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate) (func(context.Context) (string, error), error) {
	endpoint, err := c.huaweiCacheBackupInstance(ctx, scope, target, true)
	if err != nil {
		return nil, err
	}
	endpoint.Path += "/backups"
	body, err := json.Marshal(struct {
		Remark string `json:"remark"`
		Format string `json:"backup_format"`
	}{Remark: target.Marker, Format: "rdb"})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	req.GetBody = nil
	return func(ctx context.Context) (string, error) {
		return c.writeRequestClient().submitHuaweiCacheBackup(req.WithContext(ctx))
	}, nil
}

func (c *Client) huaweiCacheBackupInstance(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, prepare bool) (url.URL, error) {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return url.URL{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if c.name != provider.HuaweiECS || scope.Kind != provider.CacheInstance || !target.ValidFor(c.name) || !slices.Contains(c.profile.Regions, scope.Region) {
		return url.URL{}, &provider.Failure{Kind: provider.Unsupported}
	}
	endpoint := url.URL{Scheme: "https", Host: "dcs." + scope.Region + ".myhuaweicloud.com",
		Path: "/v2/" + c.profile.ProjectID + "/instances/" + target.ID}
	var instance struct {
		ID             string `json:"instance_id"`
		Project        string `json:"project_id"`
		Mode           string `json:"cache_mode"`
		Engine, Status string
	}
	if err := c.readHuawei(ctx, endpoint, &instance); err != nil {
		return url.URL{}, err
	}
	if instance.Project != "" && instance.Project != c.profile.ProjectID {
		return url.URL{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if instance.ID != target.ID || !strings.EqualFold(instance.Engine, "redis") ||
		!slices.Contains([]string{"ha", "cluster", "proxy"}, instance.Mode) ||
		(prepare && !cacheReady(provider.HuaweiDCS, instance.Status)) {
		return url.URL{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return endpoint, nil
}

func (c *Client) submitHuaweiCacheBackup(req *http.Request) (string, error) {
	if err := c.checkRequestBeforeSend(req.Context()); err != nil {
		return "", err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", c.httpFailure(res)
	}
	body := &io.LimitedReader{R: res.Body, N: 4097}
	decoder := json.NewDecoder(body)
	var receipt struct {
		ID string `json:"backup_id"`
	}
	if decoder.Decode(&receipt) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || body.N == 0 ||
		!provider.ValidCacheBackupID(provider.HuaweiECS, receipt.ID) {
		return "", &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return receipt.ID, nil
}

func (c *Client) ObserveCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, dispatched time.Time, receipt provider.CacheBackupReceipt, progress provider.CacheBackupProgress) (provider.ActionResult, provider.CacheBackupEvidence, error) {
	if dispatched.IsZero() {
		return "", provider.CacheBackupEvidence{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	start := dispatched.UTC().Add(-time.Minute)
	end := time.Now().UTC()
	if limit := dispatched.Add(24 * time.Hour); end.After(limit) {
		end = limit
	}
	if !end.After(start) {
		return "", provider.CacheBackupEvidence{}, &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	query := cacheBackupQuery{region: scope.Region, id: target.ID, start: start, end: end}
	if c.name == provider.AlibabaECS {
		return c.observeAlibabaCacheBackup(ctx, scope, target, query, receipt, progress)
	}
	observe := c.observeHuaweiCacheBackup
	if c.name == provider.TencentCVM {
		observe = c.observeTencentCacheBackup
	}
	status, id, err := observe(ctx, scope, target, query, receipt.RequestID)
	return status, provider.CacheBackupEvidence{BackupID: id}, err
}

func (c *Client) observeHuaweiCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, query cacheBackupQuery, receipt string) (provider.ActionResult, string, error) {
	if receipt != "" && !provider.ValidCacheBackupID(provider.HuaweiECS, receipt) {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if _, err := c.huaweiCacheBackupInstance(ctx, scope, target, false); err != nil {
		return "", "", err
	}
	match, err := findHuaweiCacheBackup(ctx, c, query, target, receipt)
	if err != nil {
		return "", "", err
	}
	switch match.Status {
	case "succeed":
		if match.Restorable == "TRUE" {
			if _, err := c.huaweiCacheBackupInstance(ctx, scope, target, false); err != nil {
				return "", "", err
			}
			return provider.ActionSucceeded, match.ID, nil
		}
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	case "failed":
		return provider.ActionFailed, "", nil
	case "expired", "deleted":
		return "", "", &provider.Failure{Kind: provider.OutcomeUnknown}
	default:
		return provider.ActionPending, "", nil
	}
}

func findHuaweiCacheBackup(ctx context.Context, c *Client, query cacheBackupQuery, target provider.CacheBackupCreate, receipt string) (huaweiCacheBackupRow, error) {
	var match huaweiCacheBackupRow
	total := -1
	seen := make(map[string]struct{})
	for offset := 0; ; offset += cacheBackupPageSize {
		page, err := c.readHuaweiCacheBackupPage(ctx, query, offset)
		if err != nil {
			return huaweiCacheBackupRow{}, err
		}
		if page.Total == nil || *page.Total < offset || *page.Total > provider.MaxCacheBackups ||
			(total != -1 && total != *page.Total) || len(page.Rows) != min(cacheBackupPageSize, *page.Total-offset) {
			return huaweiCacheBackupRow{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.Total
		for _, row := range page.Rows {
			if _, duplicate := seen[row.ID]; duplicate || row.Instance != target.ID || !provider.ValidCacheBackupID(provider.HuaweiECS, row.ID) {
				return huaweiCacheBackupRow{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[row.ID] = struct{}{}
			if row.Remark != target.Marker && (receipt == "" || row.ID != receipt) {
				continue
			}
			created, err := time.Parse(time.RFC3339Nano, row.Created)
			if err != nil || created.Before(query.start) || created.After(query.end) ||
				row.Remark != target.Marker || (receipt != "" && row.ID != receipt) ||
				match.ID != "" || row.Mode != "manual" || row.Format != "rdb" {
				return huaweiCacheBackupRow{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			match = row
		}
		if len(seen) == total {
			return match, nil
		}
	}
}
