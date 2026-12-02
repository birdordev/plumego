package publiccloud

import (
	"context"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) prepareAlibabaCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate) (func(context.Context) (provider.CacheBackupReceipt, error), error) {
	variant, err := c.checkAlibabaCacheBackupSource(ctx, scope, target, true)
	if err != nil {
		return nil, err
	}
	params := url.Values{"InstanceId": {target.ID}}
	return func(ctx context.Context) (provider.CacheBackupReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.CacheBackupReceipt{}, err
		}
		var result struct{ BackupJobID, RequestId, Code string }
		if err := c.alibaba(ctx, alibabaCacheEndpoint(scope.Region), "CreateBackup", "2015-01-01", params, &result); err != nil {
			return provider.CacheBackupReceipt{}, err
		}
		if result.Code != "" {
			return provider.CacheBackupReceipt{}, c.codeFailure(result.Code)
		}
		jobs := parseAlibabaCacheBackupJobs(result.BackupJobID)
		if !resourceID.MatchString(result.RequestId) || !provider.ValidAlibabaCacheBackupJobs(jobs) ||
			(len(jobs) > 1 && !strings.HasSuffix(variant, "/cluster")) {
			return provider.CacheBackupReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.CacheBackupReceipt{RequestID: result.RequestId, JobIDs: jobs, Variant: variant}, nil
	}, nil
}

func parseAlibabaCacheBackupJobs(value string) []string {
	if len(value) > provider.MaxAlibabaCacheBackupJobs*22 {
		return nil
	}
	value = strings.TrimSpace(value)
	if len(value) > 1 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	jobs := strings.Split(value, ",")
	for i, job := range jobs {
		jobs[i] = strings.TrimSpace(job)
	}
	return jobs
}

func (c *Client) checkAlibabaCacheBackupSource(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, prepare bool) (string, error) {
	if scope.Kind != provider.CacheInstance || !target.ValidFor(provider.AlibabaECS) {
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
	row, variant, err := c.alibabaCacheBackupSource(ctx, scope, target.ID, "redis")
	if err != nil {
		return "", err
	}
	if prepare && !cacheReady(provider.AlibabaTair, row.InstanceStatus) {
		return "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return variant, nil
}

func (c *Client) observeAlibabaCacheBackup(ctx context.Context, scope provider.Scope, target provider.CacheBackupCreate, query cacheBackupQuery, receipt provider.CacheBackupReceipt) (provider.ActionResult, provider.CacheBackupEvidence, error) {
	if !resourceID.MatchString(receipt.RequestID) || !provider.ValidAlibabaCacheBackupJobs(receipt.JobIDs) {
		// Without the accepted job IDs, a nearby backup could belong to another writer.
		return "", provider.CacheBackupEvidence{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	variant, err := c.checkAlibabaCacheBackupSource(ctx, scope, target, false)
	if err != nil {
		return "", provider.CacheBackupEvidence{}, err
	}
	if variant != receipt.Variant {
		return "", provider.CacheBackupEvidence{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	files, status, err := c.readAlibabaCacheBackupJobs(ctx, query, receipt)
	if err != nil || status != provider.ActionSucceeded {
		return status, provider.CacheBackupEvidence{}, err
	}
	evidence := provider.CacheBackupEvidence{FileIDs: make([]string, 0, len(files))}
	for _, file := range files {
		evidence.FileIDs = append(evidence.FileIDs, decimalBackupID(file.BackupId))
	}
	switch {
	case variant == alibabaCacheCluster:
		id, status, err := c.matchAlibabaCacheBackupSet(ctx, query, files)
		if err != nil || status != provider.ActionSucceeded {
			return status, provider.CacheBackupEvidence{}, err
		}
		evidence.BackupID = id
	case len(files) == 1 && files[0].NodeInstanceId == target.ID:
		evidence.BackupID = evidence.FileIDs[0]
	}
	current, err := c.checkAlibabaCacheBackupSource(ctx, scope, target, false)
	if err != nil {
		return "", provider.CacheBackupEvidence{}, err
	}
	if current != variant {
		return "", provider.CacheBackupEvidence{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return provider.ActionSucceeded, evidence, nil
}

func (c *Client) readAlibabaCacheBackupJobs(ctx context.Context, query cacheBackupQuery, receipt provider.CacheBackupReceipt) ([]alibabaCacheBackupFile, provider.ActionResult, error) {
	var files []alibabaCacheBackupFile
	seenIDs := make(map[uint64]struct{})
	seenNodes := make(map[string]struct{})
	for _, job := range receipt.JobIDs {
		rows, err := c.readAlibabaCacheBackupJob(ctx, query, job)
		if err != nil {
			return nil, "", err
		}
		if len(rows) == 0 {
			return nil, provider.ActionPending, nil
		}
		if len(receipt.JobIDs) > 1 && len(rows) != 1 {
			return nil, "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		for _, row := range rows {
			if row.BackupStatus == "Failed" {
				return nil, provider.ActionFailed, nil
			}
			_, duplicateID := seenIDs[row.BackupId]
			_, duplicateNode := seenNodes[row.NodeInstanceId]
			if duplicateID || duplicateNode || len(files) == provider.MaxCacheBackups {
				return nil, "", &provider.Failure{Kind: provider.InvalidResponse}
			}
			seenIDs[row.BackupId] = struct{}{}
			seenNodes[row.NodeInstanceId] = struct{}{}
			files = append(files, row)
		}
	}
	_, instanceFile := seenNodes[query.id]
	if (instanceFile && len(files) != 1) || (!instanceFile && strings.HasSuffix(receipt.Variant, "/standard")) {
		return nil, "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return files, provider.ActionSucceeded, nil
}

func (c *Client) readAlibabaCacheBackupJob(ctx context.Context, query cacheBackupQuery, job string) ([]alibabaCacheBackupFile, error) {
	var rows []alibabaCacheBackupFile
	total := -1
	for number := 1; ; number++ {
		params := alibabaCacheObservationParams(query, number)
		params.Set("BackupJobId", job)
		page, err := c.readAlibabaCacheFilePage(ctx, query, number, params)
		if err != nil {
			return nil, err
		}
		if page.TotalCount == nil || *page.TotalCount < len(rows) || *page.TotalCount > provider.MaxCacheBackups ||
			(total != -1 && total != *page.TotalCount) || len(page.Backups.Backup) != min(cacheBackupPageSize, *page.TotalCount-len(rows)) {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.TotalCount
		for _, row := range page.Backups.Backup {
			if !validAlibabaCacheBackupFile(query, job, row) {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			rows = append(rows, row)
		}
		if len(rows) == total {
			return rows, nil
		}
	}
}

func alibabaCacheObservationParams(query cacheBackupQuery, number int) url.Values {
	if rounded := query.end.Truncate(time.Minute); !rounded.Equal(query.end) {
		query.end = rounded.Add(time.Minute)
	}
	return alibabaCacheBackupParams(query, number)
}

func validAlibabaCacheBackupFile(query cacheBackupQuery, job string, row alibabaCacheBackupFile) bool {
	if decimalBackupID(row.BackupJobID) != job || row.BackupMode != "Manual" || row.BackupType != "FullBackup" ||
		(row.BackupDBNames != "" && row.BackupDBNames != "all") || !alibabaCacheBackupNode(query.id, row.NodeInstanceId) {
		return false
	}
	started, err := backupTime(row.BackupStartTime, time.UTC)
	if err != nil || started.Before(query.start) || started.After(query.end) {
		return false
	}
	if row.BackupStatus == "Failed" {
		return true
	}
	ended, err := backupTime(row.BackupEndTime, time.UTC)
	return row.BackupStatus == "Success" && row.BackupId > 0 && err == nil && !ended.Before(started) &&
		!ended.After(time.Now()) && alibabaCacheBackupUnexpired(row.ExpectExpireTime, ended)
}

func alibabaCacheBackupNode(instance, node string) bool {
	return node == instance || (resourceID.MatchString(node) && strings.HasPrefix(node, instance+"-") && len(node) > len(instance)+1)
}

func alibabaCacheBackupUnexpired(value string, ended time.Time) bool {
	if value == "" {
		return true
	}
	expires, err := backupTime(value, time.UTC)
	return err == nil && expires.After(ended) && expires.After(time.Now())
}
