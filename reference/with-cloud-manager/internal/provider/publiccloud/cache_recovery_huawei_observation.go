package publiccloud

import (
	"context"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

func (c *Client) findHuaweiCacheImportTask(ctx context.Context, region string, spec provider.CacheRecovery, name, receipt string) (string, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if receipt != "" {
		if !huaweiCacheImportTaskID.MatchString(receipt) {
			return "", invalid
		}
		return receipt, nil
	}
	const limit = 100
	var found string
	total := -1
	seen := make(map[string]struct{})
	for offset := 0; ; offset += limit {
		endpoint := c.huaweiCacheImportEndpoint(region, "/migration-tasks")
		endpoint.RawQuery = url.Values{"name": {name}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)}}.Encode()
		var result struct {
			Count *int
			Tasks []struct {
				ID     string `json:"task_id"`
				Name   string `json:"task_name"`
				Source string `json:"source_instance_id"`
				Target string `json:"target_instance_id"`
				Kind   string `json:"migration_type"`
				Method string `json:"migration_method"`
			} `json:"migration_tasks"`
		}
		if err := c.readHuawei(ctx, endpoint, &result); err != nil {
			return "", err
		}
		if result.Count == nil || *result.Count < offset || *result.Count > 1000 || result.Tasks == nil ||
			(total != -1 && total != *result.Count) || len(result.Tasks) != min(limit, *result.Count-offset) {
			return "", invalid
		}
		total = *result.Count
		for _, row := range result.Tasks {
			if _, duplicate := seen[row.ID]; duplicate || !huaweiCacheImportTaskID.MatchString(row.ID) {
				return "", invalid
			}
			seen[row.ID] = struct{}{}
			if row.Name == name {
				if found != "" || (row.Source != "" && row.Source != spec.SourceID) ||
					row.Target != spec.DestinationID || row.Kind != huaweiCacheImportKind || row.Method != huaweiCacheImportMethod {
					return "", invalid
				}
				found = row.ID
			}
		}
		if len(seen) == total {
			return found, nil
		}
	}
}

func (c *Client) readHuaweiCacheImportOutcome(ctx context.Context, region string, spec provider.CacheRecovery, name, id string) (provider.ActionResult, error) {
	endpoint := c.huaweiCacheImportEndpoint(region, "/migration-task/"+id)
	type instance struct {
		ID           string
		DB           string
		ProxyMultiDB bool `json:"proxy_multi_db"`
	}
	var result struct {
		ID     string                  `json:"task_id"`
		Name   string                  `json:"task_name"`
		Kind   string                  `json:"migration_type"`
		Method string                  `json:"migration_method"`
		Backup huaweiCacheImportBackup `json:"backup_files"`
		Source instance                `json:"source_instance"`
		Target instance                `json:"target_instance"`
		Status string
	}
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return "", err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if result.ID != id || result.Name != name || result.Kind != huaweiCacheImportKind || result.Method != huaweiCacheImportMethod ||
		result.Target.ID != spec.DestinationID || (result.Source.ID != "" && result.Source.ID != spec.SourceID) ||
		result.Backup.Source != "backup_record" || result.Backup.ID != spec.BackupID ||
		(spec.DestinationMode != "" && (result.Source.ID != spec.SourceID ||
			result.Source.ProxyMultiDB != spec.ProxyMultiDB || result.Target.ProxyMultiDB != spec.ProxyMultiDB ||
			!validHuaweiImportDB(result.Source.DB, spec.ProxyMultiDB) || !validHuaweiImportDB(result.Target.DB, spec.ProxyMultiDB))) {
		return "", invalid
	}
	switch result.Status {
	case "SUCCESS":
		return provider.ActionSucceeded, nil
	case "MIGRATING", "FULLMIGRATING", "RUNNING":
		return provider.ActionPending, nil
	default:
		return "", invalid
	}
}

func validHuaweiImportDB(db string, multiDB bool) bool {
	return db == "" || (!multiDB && db == "0")
}
