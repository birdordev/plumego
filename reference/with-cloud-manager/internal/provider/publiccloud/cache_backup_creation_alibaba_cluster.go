package publiccloud

import (
	"context"
	"time"

	"with-cloud-manager/internal/provider"
)

type alibabaClusterBackupEvidence struct {
	ClusterBackupId, ClusterBackupStatus, ClusterBackupMode        string
	ClusterBackupStartTime, ClusterBackupEndTime, ExpectExpireTime string
	IsAvail                                                        *int
	Backups                                                        []struct{ BackupId, InstanceName, IsAvail, BackupStatus string }
}

func (c *Client) matchAlibabaCacheBackupSet(ctx context.Context, query cacheBackupQuery, files []alibabaCacheBackupFile) (string, provider.ActionResult, error) {
	expected := make(map[string]string, len(files))
	for _, file := range files {
		expected[decimalBackupID(file.BackupId)] = file.NodeInstanceId
	}
	var match string
	seen := make(map[string]struct{})
	for number := 1; ; number++ {
		params := alibabaCacheObservationParams(query, number)
		params.Set("NoShardBackup", "False")
		var result struct {
			PageNumber, PageSize *int
			Code                 string
			ClusterBackups       []alibabaClusterBackupEvidence
		}
		if err := c.alibaba(ctx, alibabaCacheEndpoint(query.region), "DescribeClusterBackupList", "2015-01-01", params, &result); err != nil {
			return "", "", err
		}
		if result.Code != "" {
			return "", "", c.codeFailure(result.Code)
		}
		if !validAlibabaCacheBackupPage(result.PageNumber, result.PageSize, number) || result.ClusterBackups == nil ||
			len(result.ClusterBackups) > cacheBackupPageSize || len(seen)+len(result.ClusterBackups) > provider.MaxCacheBackups {
			return "", "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		for _, candidate := range result.ClusterBackups {
			if _, duplicate := seen[candidate.ClusterBackupId]; duplicate || !resourceID.MatchString(candidate.ClusterBackupId) {
				return "", "", &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[candidate.ClusterBackupId] = struct{}{}
			matched, err := validateAlibabaCacheBackupSet(query, candidate, expected)
			if err != nil {
				return "", "", err
			}
			if matched {
				if match != "" {
					return "", "", &provider.Failure{Kind: provider.InvalidResponse}
				}
				match = candidate.ClusterBackupId
			}
		}
		if len(result.ClusterBackups) < cacheBackupPageSize {
			break
		}
	}
	if match == "" {
		return "", provider.ActionPending, nil
	}
	return match, provider.ActionSucceeded, nil
}

func validateAlibabaCacheBackupSet(query cacheBackupQuery, candidate alibabaClusterBackupEvidence, expected map[string]string) (bool, error) {
	matched := make(map[string]struct{})
	for _, file := range candidate.Backups {
		node, ok := expected[file.BackupId]
		if !ok {
			continue
		}
		if _, duplicate := matched[file.BackupId]; duplicate || file.InstanceName != node ||
			(candidate.ClusterBackupStatus == "OK" && (file.IsAvail != "1" || file.BackupStatus != "OK")) {
			return false, &provider.Failure{Kind: provider.InvalidResponse}
		}
		matched[file.BackupId] = struct{}{}
	}
	if len(matched) == 0 || candidate.ClusterBackupStatus == "RUNNING" {
		return false, nil
	}
	start, startErr := backupTime(candidate.ClusterBackupStartTime, time.UTC)
	end, endErr := backupTime(candidate.ClusterBackupEndTime, time.UTC)
	if len(matched) != len(expected) || len(matched) != len(candidate.Backups) || candidate.IsAvail == nil || *candidate.IsAvail != 1 ||
		!provider.ValidCacheBackupID(provider.AlibabaECS, candidate.ClusterBackupId) || candidate.ClusterBackupMode != "Manual" || candidate.ClusterBackupStatus != "OK" ||
		startErr != nil || start.Before(query.start) || start.After(query.end) || endErr != nil || end.Before(start) ||
		end.After(time.Now()) || !alibabaCacheBackupUnexpired(candidate.ExpectExpireTime, end) {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return true, nil
}
