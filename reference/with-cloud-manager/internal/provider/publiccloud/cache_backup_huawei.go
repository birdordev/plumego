package publiccloud

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

type huaweiCacheBackupRow struct {
	ID         string `json:"backup_id"`
	Instance   string `json:"instance_id"`
	Mode       string `json:"backup_type"`
	Created    string `json:"created_at"`
	Updated    string `json:"updated_at"`
	Restorable string `json:"is_support_restore"`
	Remark     string
	Format     string `json:"backup_format"`
	Status     string
	Size       *int64
}

type huaweiCacheBackupList struct {
	Total *int                   `json:"total_num"`
	Rows  []huaweiCacheBackupRow `json:"backup_record_response"`
}

func (c *Client) readHuaweiCacheBackupPage(ctx context.Context, query cacheBackupQuery, offset int) (huaweiCacheBackupList, error) {
	const layout = "20060102150405"
	params := url.Values{
		"begin_time": {query.start.UTC().Format(layout)}, "end_time": {query.end.UTC().Format(layout)},
		"offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(cacheBackupPageSize)},
	}
	endpoint := url.URL{
		Scheme: "https", Host: "dcs." + query.region + ".myhuaweicloud.com",
		Path: "/v2/" + c.profile.ProjectID + "/instances/" + query.id + "/backups", RawQuery: params.Encode(),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return huaweiCacheBackupList{}, err
	}
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	var response huaweiCacheBackupList
	status, err := c.requestStatus(req, &response, http.StatusNoContent)
	if err != nil {
		return huaweiCacheBackupList{}, err
	}
	if status == http.StatusNoContent {
		return huaweiCacheBackupList{Rows: []huaweiCacheBackupRow{}, Total: new(int)}, nil
	}
	if response.Rows == nil {
		return huaweiCacheBackupList{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return response, nil
}

func (c *Client) huaweiCacheBackupPage(ctx context.Context, query cacheBackupQuery, offset int) (cacheBackupPage, error) {
	response, err := c.readHuaweiCacheBackupPage(ctx, query, offset)
	if err != nil {
		return cacheBackupPage{}, err
	}
	rows := make([]provider.CacheBackup, 0, len(response.Rows))
	for _, native := range response.Rows {
		if native.Instance != query.id {
			return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		row, err := makeCacheBackup(native.ID, "instance", backupMode(native.Mode),
			huaweiCacheBackupStatus(native.Status), native.Created, "", query.end.UTC().Location())
		if err != nil {
			return cacheBackupPage{}, err
		}
		row.SizeBytes = native.Size
		switch native.Restorable {
		case "TRUE", "FALSE":
			restorable := native.Restorable == "TRUE" && row.Status == "ready"
			row.Restorable = &restorable
		case "":
		default:
			return cacheBackupPage{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		rows = append(rows, row)
	}
	return cacheBackupPage{rows: rows, total: response.Total}, nil
}

func huaweiCacheBackupStatus(status string) string {
	switch status {
	case "waiting", "backuping":
		return "pending"
	case "succeed":
		return "ready"
	case "failed", "expired", "deleted":
		return status
	default:
		return "unknown"
	}
}
