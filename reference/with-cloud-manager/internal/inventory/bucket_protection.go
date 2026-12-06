package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/migrations"
)

const DefaultBucketProtectionWindow = 86400
const DefaultBucketProtectionLimit = 50

var bucketProtectionLocation = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type BucketProtectionQuery struct {
	Tenant, Project, Provider, Account, Location, Finding, After string
	Window, Limit                                                int
}

type BucketProtectionCount struct {
	Fresh      int64 `json:"fresh"`
	Stale      int64 `json:"stale"`
	Unobserved int64 `json:"unobserved"`
	Flagged    int64 `json:"flagged"`
}

type BucketPublicAccessBlockCount struct {
	BucketProtectionCount
	NotApplicable int64 `json:"not_applicable"`
}

type BucketProtectionSummary struct {
	Total                int64                        `json:"total"`
	InventoryUnavailable int64                        `json:"inventory_unavailable"`
	Encryption           BucketProtectionCount        `json:"encryption"`
	Versioning           BucketProtectionCount        `json:"versioning"`
	ACL                  BucketProtectionCount        `json:"acl"`
	PublicAccessBlock    BucketPublicAccessBlockCount `json:"public_access_block"`
	Replication          BucketProtectionCount        `json:"replication"`
	Lifecycle            BucketProtectionCount        `json:"lifecycle"`
	Retention            BucketProtectionCount        `json:"retention"`
}

type BucketProtectionObservation struct {
	Status     string     `json:"status"`
	State      string     `json:"state,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

type BucketLifecycleProtectionObservation struct {
	BucketProtectionObservation
	ExpirationConfigured *bool `json:"expiration_configured,omitempty"`
}

type BucketProtectionItem struct {
	ID                 string                               `json:"id"`
	Name               string                               `json:"name"`
	Provider           string                               `json:"provider"`
	Account            string                               `json:"account"`
	Location           string                               `json:"location"`
	InventoryAvailable bool                                 `json:"inventory_available"`
	Encryption         BucketProtectionObservation          `json:"encryption"`
	Versioning         BucketProtectionObservation          `json:"versioning"`
	ACL                BucketProtectionObservation          `json:"acl"`
	PublicAccessBlock  BucketProtectionObservation          `json:"public_access_block"`
	Replication        BucketProtectionObservation          `json:"replication"`
	Lifecycle          BucketLifecycleProtectionObservation `json:"lifecycle"`
	Retention          BucketProtectionObservation          `json:"retention"`
}

type BucketProtectionReport struct {
	AsOf    time.Time               `json:"as_of"`
	Window  int                     `json:"window_seconds"`
	Summary BucketProtectionSummary `json:"summary"`
	Items   []BucketProtectionItem  `json:"items"`
	Next    string                  `json:"next,omitempty"`
}

func (q BucketProtectionQuery) position() (account, id string, err error) {
	if !validConfigurationQueryValue(q.Tenant, 256) || !validConfigurationQueryValue(q.Project, 256) ||
		q.Window < 60 || q.Window > 604800 || q.Limit < 1 || q.Limit > 100 ||
		(q.Account != "" && !freshnessFilterID.MatchString(q.Account)) ||
		(q.Location != "" && !bucketProtectionLocation.MatchString(q.Location)) {
		return "", "", ErrInvalidQuery
	}
	switch q.Provider {
	case "", provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
	default:
		return "", "", ErrInvalidQuery
	}
	switch q.Finding {
	case "", "inventory_unavailable", "encryption_unconfigured", "versioning_inactive", "encryption_needs_observation", "versioning_needs_observation",
		"acl_public", "acl_needs_observation", "public_access_block_incomplete", "public_access_block_needs_observation",
		"replication_not_active", "replication_needs_observation", "lifecycle_expiration_configured", "lifecycle_needs_observation",
		"retention_incomplete", "retention_unconfigured", "retention_pending_lock", "retention_needs_observation":
	default:
		return "", "", ErrInvalidQuery
	}
	if q.After == "" {
		return "", "", nil
	}
	account, id, ok := strings.Cut(q.After, "/")
	if !ok || !freshnessFilterID.MatchString(account) || !provider.ValidBucketAssetID(id) || (q.Account != "" && q.Account != account) {
		return "", "", ErrInvalidQuery
	}
	return account, id, nil
}

const bucketProtectionSnapshotJoins = `
	LEFT JOIN cmp_bucket_encryption AS e ON (e.scope_id,e.external_id)=(s.scope_id,o.external_id)
		AND e.credential_revision=a.credential_revision AND e.location=o.object_bucket->>'location'
	LEFT JOIN cmp_bucket_versioning AS v ON (v.scope_id,v.external_id)=(s.scope_id,o.external_id)
		AND v.credential_revision=a.credential_revision AND v.location=o.object_bucket->>'location'
	LEFT JOIN cmp_bucket_acl AS l ON (l.scope_id,l.external_id)=(s.scope_id,o.external_id)
		AND l.credential_revision=a.credential_revision AND l.location=o.object_bucket->>'location'`

const bucketPublicAccessBlockSnapshotJoin = `
	LEFT JOIN cmp_bucket_public_access_block AS b ON (b.scope_id,b.external_id)=(s.scope_id,o.external_id)
		AND a.provider IN ('alibaba-ecs','huawei-ecs')
		AND b.credential_revision=a.credential_revision AND b.location=o.object_bucket->>'location'`

const bucketDataProtectionSnapshotJoins = `
	LEFT JOIN cmp_bucket_replication AS r ON (r.scope_id,r.external_id)=(s.scope_id,o.external_id)
		AND r.credential_revision=a.credential_revision AND r.location=o.object_bucket->>'location'
	LEFT JOIN cmp_bucket_lifecycle AS y ON (y.scope_id,y.external_id)=(s.scope_id,o.external_id)
		AND y.credential_revision=a.credential_revision AND y.location=o.object_bucket->>'location'
		AND y.state->>'status' IN ('unconfigured','inactive','active')
	LEFT JOIN cmp_bucket_retention AS t ON (t.scope_id,t.external_id)=(s.scope_id,o.external_id)
		AND t.credential_revision=a.credential_revision AND t.location=o.object_bucket->>'location'
		AND t.state->>'state' IN ('unconfigured','object_lock','bucket_in_progress','bucket_locked')`

const bucketLifecycleExpirationConfigured = `(y.state->>'status'='active' AND COALESCE(
	(jsonb_typeof(y.state->'current_expiration_rules')='number' AND y.state->'current_expiration_rules' > '0'::jsonb)
	OR (jsonb_typeof(y.state->'previous_expiration_rules')='number' AND y.state->'previous_expiration_rules' > '0'::jsonb),false))`

const bucketProtectionBase = `WITH visible AS (
	SELECT o.external_id AS id,o.name,s.account_id AS account,a.provider,o.object_bucket->>'location' AS location,
		COALESCE((` + currentObjectBucket + `),false) AS inventory_available,
		e.state AS encryption_state,e.observed_at AS encryption_time,v.state AS versioning_state,v.observed_at AS versioning_time,
		l.state AS acl_state,l.observed_at AS acl_time,
		b.state AS block_state,b.observed_at AS block_time,
		r.state AS replication_state,r.observed_at AS replication_time,
		y.state->>'status' AS lifecycle_state,y.observed_at AS lifecycle_time,
		` + bucketLifecycleExpirationConfigured + ` AS lifecycle_expiration_configured,
		t.state->>'state' AS retention_state,t.observed_at AS retention_time
	FROM cmp_inventory_scopes AS s
	JOIN cmp_inventory_objects AS o USING (scope_id)
	JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)` + bucketProtectionSnapshotJoins + bucketPublicAccessBlockSnapshotJoin + bucketDataProtectionSnapshotJoins + directInventoryOwnershipJoins + `
	WHERE s.tenant_id=$1 AND s.kind='object-bucket' AND s.region='global'
		AND o.removed_at IS NULL AND o.object_bucket IS NOT NULL
		AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs') AND (` + directAssetVisibility + `)
		AND ($3='' OR a.provider=$3) AND ($4='' OR s.account_id=$4)
		AND ($5='' OR o.object_bucket->>'location'=$5)
)`

func (s Store) BucketProtection(ctx context.Context, token string, q BucketProtectionQuery) (BucketProtectionReport, error) {
	account, id, err := q.position()
	if err != nil {
		return BucketProtectionReport{}, err
	}
	report := BucketProtectionReport{Window: q.Window}
	var items []byte
	err = s.readProject(ctx, token, Query{Tenant: q.Tenant, Project: q.Project}, func(tx *sql.Tx) error {
		summary := &report.Summary
		return tx.QueryRowContext(ctx, bucketProtectionBase+migrations.BucketProtection(),
			q.Tenant, q.Project, q.Provider, q.Account, q.Location, q.Window, q.Finding, account, id, q.Limit+1).Scan(
			&report.AsOf, &summary.Total, &summary.InventoryUnavailable,
			&summary.Encryption.Fresh, &summary.Encryption.Stale, &summary.Encryption.Unobserved, &summary.Encryption.Flagged,
			&summary.Versioning.Fresh, &summary.Versioning.Stale, &summary.Versioning.Unobserved, &summary.Versioning.Flagged,
			&summary.ACL.Fresh, &summary.ACL.Stale, &summary.ACL.Unobserved, &summary.ACL.Flagged,
			&summary.PublicAccessBlock.Fresh, &summary.PublicAccessBlock.Stale, &summary.PublicAccessBlock.Unobserved,
			&summary.PublicAccessBlock.Flagged, &summary.PublicAccessBlock.NotApplicable,
			&summary.Replication.Fresh, &summary.Replication.Stale, &summary.Replication.Unobserved, &summary.Replication.Flagged,
			&summary.Lifecycle.Fresh, &summary.Lifecycle.Stale, &summary.Lifecycle.Unobserved, &summary.Lifecycle.Flagged,
			&summary.Retention.Fresh, &summary.Retention.Stale, &summary.Retention.Unobserved, &summary.Retention.Flagged, &items)
	})
	if err != nil {
		return BucketProtectionReport{}, err
	}
	if err := json.Unmarshal(items, &report.Items); err != nil {
		return BucketProtectionReport{}, err
	}
	if len(report.Items) > q.Limit {
		report.Items = report.Items[:q.Limit]
		last := report.Items[q.Limit-1]
		report.Next = last.Account + "/" + last.ID
	}
	return report, nil
}
