package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const WebsiteGatewayRulesMigration = "0447_local_website_gateway_rules"
const maxWebsiteGatewayRulesPerDay = 64

var websiteGatewayRule = regexp.MustCompile(`^(gateway|site)/[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type WebsiteGatewayRuleBlock struct {
	Minute time.Time `json:"minute"`
	Rule   string    `json:"rule"`
	Blocks int64     `json:"blocks"`
}

type WebsiteGatewayRuleTotal struct {
	Rule   string `json:"rule"`
	Blocks int64  `json:"blocks"`
}

type WebsiteGatewayRuleReport struct {
	Items []WebsiteGatewayRuleTotal `json:"items"`
	Other int64                     `json:"other"`
}

type gatewayRuleKey struct {
	minute int64
	rule   string
}

func MigrateWebsiteGatewayRules(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, WebsiteGatewayRulesMigration)
}

func (b WebsiteTrafficBatch) validGatewayRules(available map[int64]int64) bool {
	if len(b.RuleBlocks) == 0 {
		return true
	}
	if b.Format != "caddy" || len(b.RuleBlocks) > maxTrafficRecords {
		return false
	}
	seen := make(map[gatewayRuleKey]bool, len(b.RuleBlocks))
	for _, item := range b.RuleBlocks {
		minute := item.Minute.Unix()
		key := gatewayRuleKey{minute: minute, rule: item.Rule}
		if seen[key] || !item.Minute.Equal(item.Minute.Truncate(time.Minute)) || !websiteGatewayRule.MatchString(item.Rule) ||
			item.Blocks <= 0 || item.Blocks > available[minute] {
			return false
		}
		seen[key] = true
		available[minute] -= item.Blocks
	}
	return true
}

func applyWebsiteGatewayRules(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, site string, rules []WebsiteGatewayRuleBlock) error {
	if len(rules) == 0 {
		return nil
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, migrations.LocalWebsiteGatewayRulesApply(), scope.Tenant, scope.Project, connector, site, raw, maxWebsiteGatewayRulesPerDay)
	return err
}

func readWebsiteGatewayRules(ctx context.Context, tx *sql.Tx, args []any, daily bool, result *WebsiteTrafficHistory) (retErr error) {
	if result.Total.GatewayBlocks == 0 {
		return nil
	}
	where := ` AND NOT daily AND at>=transaction_timestamp()-$5::bigint * INTERVAL '1 second'`
	if daily {
		where = ` AND daily AND at BETWEEN
			(((transaction_timestamp() AT TIME ZONE 'UTC')::date-($5::integer-1))::timestamp AT TIME ZONE 'UTC')
			AND (((transaction_timestamp() AT TIME ZONE 'UTC')::date)::timestamp AT TIME ZONE 'UTC')`
	}
	rows, err := tx.QueryContext(ctx, `SELECT rule,SUM(blocks)::bigint FROM cmp_local_website_gateway_rule_counts`+
		websiteTrafficScope+where+` GROUP BY rule ORDER BY SUM(blocks) DESC,rule COLLATE "C" LIMIT 20`, args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	report := WebsiteGatewayRuleReport{Items: []WebsiteGatewayRuleTotal{}, Other: result.Total.GatewayBlocks}
	for rows.Next() {
		var item WebsiteGatewayRuleTotal
		if err := rows.Scan(&item.Rule, &item.Blocks); err != nil {
			return err
		}
		report.Items = append(report.Items, item)
		report.Other -= item.Blocks
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if report.Other < 0 {
		return errors.New("gateway rule counts exceed the website total")
	}
	result.GatewayRules = &report
	return nil
}

func pruneWebsiteGatewayRules(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `WITH expired AS (
		SELECT connector_id,site_id,daily,at,rule FROM cmp_local_website_gateway_rule_counts
		WHERE (tenant_id,project_id)=($1,$2) AND (
			(NOT daily AND at<statement_timestamp()-INTERVAL '7 days')
			OR (daily AND at<(((statement_timestamp() AT TIME ZONE 'UTC')::date-89)::timestamp AT TIME ZONE 'UTC'))
		) ORDER BY at LIMIT 2000
	)
	DELETE FROM cmp_local_website_gateway_rule_counts c USING expired e
	WHERE (c.tenant_id,c.project_id,c.connector_id,c.site_id,c.daily,c.at,c.rule)=($1,$2,e.connector_id,e.site_id,e.daily,e.at,e.rule)`, tenant, project)
	return err
}
