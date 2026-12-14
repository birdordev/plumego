package localruntime

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const FirewallScanCorrelationMigration = "0448_local_firewall_scan_correlation"
const firewallScanMaxTags = 16

var firewallScanSourceTag = regexp.MustCompile(`^[0-9a-f]{64}$`)

func MigrateFirewallScanCorrelation(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, FirewallScanCorrelationMigration)
}

func (a agent) firewallScanTags(report delivery.FirewallScanReport) ([]string, error) {
	if a.config.FirewallScanKeyFile == "" {
		return nil, nil
	}
	key, err := privateFile(a.config.FirewallScanKeyFile, sha256.Size)
	defer clear(key)
	if err != nil || len(key) != sha256.Size {
		return nil, errors.New("firewall scan correlation key unavailable")
	}
	return tagFirewallScanSources(key, a.projectScope, report)
}

func tagFirewallScanSources(key []byte, scope string, report delivery.FirewallScanReport) ([]string, error) {
	signals := report.Signals[:min(len(report.Signals), firewallScanMaxTags)]
	tags := make([]string, 0, len(signals))
	domain := "firewall-scan-source-v1\x00" + scope + "\x00" + report.Until.UTC().Format(time.DateOnly) + "\x00"
	for _, signal := range signals {
		tag := hmac.New(sha256.New, key)
		if _, err := tag.Write(append([]byte(domain), signal.Source.Unmap().AsSlice()...)); err != nil {
			return nil, err
		}
		tags = append(tags, hex.EncodeToString(tag.Sum(nil)))
	}
	return tags, nil
}

func validFirewallScanTags(tags []string, detected bool) bool {
	if len(tags) > firewallScanMaxTags || len(tags) != 0 && !detected {
		return false
	}
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		if _, duplicate := seen[tag]; duplicate || !firewallScanSourceTag.MatchString(tag) {
			return false
		}
		seen[tag] = struct{}{}
	}
	return true
}

type firewallScanCorrelationSite struct {
	Connector       string    `json:"connector"`
	Scope           string    `json:"scope"`
	ObservedThrough time.Time `json:"observed_through"`
}

type firewallScanCorrelation struct {
	Subject        string                        `json:"subject"`
	Sites          []firewallScanCorrelationSite `json:"sites"`
	ConnectorCount int                           `json:"connector_count"`
}

type firewallScanCorrelations struct {
	Items []firewallScanCorrelation `json:"items"`
}

func (s Store) firewallScanCorrelations(ctx context.Context, token string, scope identity.Scope, subject string) (firewallScanCorrelations, error) {
	result := firewallScanCorrelations{Items: []firewallScanCorrelation{}}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		rows, err := tx.QueryContext(ctx, `SELECT subject,count(DISTINCT connector_id),
			to_json((array_agg(jsonb_build_object('connector',connector_id,'scope',scope,
				'observed_through',observed_through) ORDER BY observed_through DESC,connector_id,scope))[1:20])::text
			FROM cmp_local_firewall_scan_recent_sources
			WHERE (tenant_id,project_id)=($1,$2) AND ($3='' OR subject=$3)
			GROUP BY subject HAVING count(DISTINCT connector_id)>1
			ORDER BY count(DISTINCT connector_id) DESC,max(observed_through) DESC,subject LIMIT 20`, scope.Tenant, scope.Project, subject)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var item firewallScanCorrelation
			var raw string
			if err := rows.Scan(&item.Subject, &item.ConnectorCount, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &item.Sites); err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		return rows.Err()
	})
	return result, err
}
