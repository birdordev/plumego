package publiccloud

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkAlibabaSQLServerRecoveryDatabases(ctx context.Context, region, id string) error {
	const pageSize, maxDatabases = 100, 10000
	expected := -1
	seen := make(map[string]struct{})
	for page := 1; ; page++ {
		query := url.Values{"DBInstanceId": {id}, "PageNumber": {strconv.Itoa(page)}, "PageSize": {strconv.Itoa(pageSize)}}
		var result struct {
			Databases struct {
				Database []struct {
					DBInstanceId, DBName, DBStatus, Engine string
					PageNumber, PageSize, TotalCount       *int
				}
			}
		}
		if err := c.alibabaRDSRPC(ctx, region, "DescribeDatabases", query, &result); err != nil {
			return err
		}
		rows := result.Databases.Database
		offset := (page - 1) * pageSize
		if len(rows) == 0 || rows[0].TotalCount == nil {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		total := *rows[0].TotalCount
		if total <= offset || total > maxDatabases || (expected >= 0 && total != expected) || len(rows) != min(pageSize, total-offset) {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		expected = total
		for _, row := range rows {
			if _, duplicate := seen[row.DBName]; duplicate || row.DBName == "" || len(row.DBName) > 512 ||
				row.DBInstanceId != id || !strings.EqualFold(row.Engine, "sqlserver") ||
				row.PageNumber == nil || *row.PageNumber != page || row.PageSize == nil || *row.PageSize != pageSize ||
				row.TotalCount == nil || *row.TotalCount != total {
				return &provider.Failure{Kind: provider.InvalidResponse}
			}
			if row.DBStatus != "Running" {
				return &provider.Failure{Kind: provider.CreationBlocked}
			}
			seen[row.DBName] = struct{}{}
		}
		if len(seen) == expected {
			return nil
		}
	}
}
