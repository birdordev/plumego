package publiccloud

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkDatabaseBackupScope(scope provider.Scope, target provider.DatabaseBackupCreate) error {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.DatabaseInstance || !target.ValidFor(c.name) || !slices.Contains(c.profile.Regions, scope.Region) {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	return nil
}

func (c *Client) PrepareDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate) (func(context.Context) (provider.DatabaseBackupReceipt, error), error) {
	if !c.profile.AllowDatabaseBackup || c.beforeWrite == nil {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if err := c.checkDatabaseBackupScope(scope, target); err != nil {
		return nil, err
	}
	switch c.name {
	case provider.AlibabaECS:
		return c.prepareAlibabaDatabaseBackup(ctx, scope, target)
	case provider.TencentCVM:
		return c.prepareTencentDatabaseBackup(ctx, scope, target)
	default:
		return c.prepareHuaweiDatabaseBackup(ctx, scope, target)
	}
}

func (c *Client) prepareHuaweiDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate) (func(context.Context) (provider.DatabaseBackupReceipt, error), error) {
	rows, total, err := c.huaweiRDSRows(ctx, scope.Region, 0, target.ID)
	if err != nil {
		return nil, err
	}
	if total == nil || *total != 1 || len(rows) != 1 || rows[0].ID != target.ID || rows[0].Region != scope.Region ||
		(rows[0].Project != "" && rows[0].Project != c.profile.ProjectID) || !strings.EqualFold(rows[0].Datastore.Type, target.Engine) ||
		!databaseReady(provider.HuaweiRDS, rows[0].Status) || (rows[0].Type != "Single" && rows[0].Type != "Ha") {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	body, err := json.Marshal(struct {
		ID   string `json:"instance_id"`
		Name string `json:"name"`
	}{ID: target.ID, Name: target.Marker})
	if err != nil {
		return nil, err
	}
	endpoint := c.huaweiRDSURL(scope.Region, "/backups", nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	req.GetBody = nil
	return func(ctx context.Context) (provider.DatabaseBackupReceipt, error) {
		id, err := c.writeRequestClient().submitHuaweiDatabaseBackup(req.WithContext(ctx), target)
		return provider.DatabaseBackupReceipt{RequestID: id}, err
	}, nil
}

func (c *Client) submitHuaweiDatabaseBackup(req *http.Request, target provider.DatabaseBackupCreate) (string, error) {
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
	body := &io.LimitedReader{R: res.Body, N: 16385}
	decoder := json.NewDecoder(body)
	var result struct{ Backup huaweiBackup }
	if decoder.Decode(&result) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || body.N == 0 ||
		!matchHuaweiDatabaseBackup(result.Backup, target) {
		return "", &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return result.Backup.ID, nil
}

func matchHuaweiDatabaseBackup(backup huaweiBackup, target provider.DatabaseBackupCreate) bool {
	return provider.ValidManualDatabaseBackupID(provider.HuaweiECS, backup.ID) && backup.Instance == target.ID &&
		backup.Name == target.Marker && backup.Type == "manual" && len(backup.Databases) == 0
}

func (c *Client) ObserveDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate,
	dispatched time.Time, receipt provider.DatabaseBackupReceipt) (provider.ActionResult, string, error) {
	if err := c.checkDatabaseBackupScope(scope, target); err != nil {
		return "", "", err
	}
	now := time.Now().UTC()
	if dispatched.IsZero() || dispatched.Before(now.Add(-provider.DatabaseBackupWindow)) || dispatched.After(now) ||
		!receipt.ValidFor(c.name, target.Engine) {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch c.name {
	case provider.AlibabaECS:
		return c.observeAlibabaDatabaseBackup(ctx, scope, target, dispatched, now, receipt)
	case provider.TencentCVM:
		return c.observeTencentDatabaseBackup(ctx, scope, target, dispatched.UTC().Truncate(time.Second), now, receipt)
	default:
		return c.observeHuaweiDatabaseBackup(ctx, scope, target, dispatched.UTC().Truncate(time.Second), now, receipt.RequestID)
	}
}

func (c *Client) observeHuaweiDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate,
	start, now time.Time, receipt string) (provider.ActionResult, string, error) {
	const stamp = "2006-01-02T15:04:05-0700"
	query := url.Values{"instance_id": {target.ID}, "backup_type": {"manual"}, "limit": {strconv.Itoa(databaseBackupPageSize)},
		"begin_time": {start.Format(stamp)}, "end_time": {now.Add(time.Second).Format(stamp)}}
	if receipt != "" {
		query.Set("backup_id", receipt)
	}
	evidence, err := c.findHuaweiDatabaseBackup(ctx, scope.Region, target, query, receipt)
	if err != nil {
		return "", "", err
	}
	if evidence.ID == "" {
		return provider.ActionPending, "", nil
	}
	begin, err := backupTime(evidence.Start, time.UTC)
	if err != nil || begin.Before(start) || begin.After(now) {
		return "", "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch evidence.Status {
	case "BUILDING":
		return provider.ActionPending, "", nil
	case "FAILED":
		return provider.ActionFailed, "", nil
	case "COMPLETED":
		end, err := backupTime(evidence.End, time.UTC)
		if err == nil && !end.Before(begin) && !end.After(now) {
			return provider.ActionSucceeded, evidence.ID, nil
		}
	}
	return "", "", &provider.Failure{Kind: provider.InvalidResponse}
}

func (c *Client) findHuaweiDatabaseBackup(ctx context.Context, region string, target provider.DatabaseBackupCreate,
	query url.Values, receipt string) (huaweiBackup, error) {
	var found huaweiBackup
	total := -1
	seen := make(map[string]struct{})
	for offset := 0; ; offset += databaseBackupPageSize {
		query.Set("offset", strconv.Itoa(offset))
		endpoint := c.huaweiRDSURL(region, "/backups", query)
		var result struct {
			Backups []huaweiBackup
			Total   *int `json:"total_count"`
		}
		if err := c.readHuawei(ctx, endpoint, &result); err != nil {
			return huaweiBackup{}, err
		}
		if result.Total == nil || *result.Total < offset || *result.Total > provider.MaxDatabaseBackups ||
			(total >= 0 && *result.Total != total) || (receipt != "" && *result.Total > 1) ||
			result.Backups == nil || len(result.Backups) != min(databaseBackupPageSize, *result.Total-offset) {
			return huaweiBackup{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *result.Total
		for _, backup := range result.Backups {
			if _, duplicate := seen[backup.ID]; duplicate || !provider.ValidManualDatabaseBackupID(c.name, backup.ID) ||
				backup.Instance != target.ID || backup.Type != "manual" || !strings.EqualFold(backup.Datastore.Type, target.Engine) ||
				(receipt != "" && (backup.ID != receipt || backup.Name != target.Marker)) {
				return huaweiBackup{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[backup.ID] = struct{}{}
			if backup.Name == target.Marker {
				if found.ID != "" || !matchHuaweiDatabaseBackup(backup, target) {
					return huaweiBackup{}, &provider.Failure{Kind: provider.InvalidResponse}
				}
				found = backup
			}
		}
		if offset+len(result.Backups) == total {
			return found, nil
		}
	}
}
