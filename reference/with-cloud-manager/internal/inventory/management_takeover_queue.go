package inventory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const PendingTakeoverQueueMigration = "0247_pending_takeover_queue"

type TakeoverItem struct {
	ManagementTakeover
	Account   string        `json:"account"`
	Region    string        `json:"region"`
	Kind      provider.Kind `json:"kind"`
	AssetID   string        `json:"asset_id"`
	Name      string        `json:"name"`
	Requester string        `json:"requester"`
	CreatedAt time.Time     `json:"created_at"`
}

type PendingTakeoverPage struct {
	Items []TakeoverItem `json:"items"`
	Next  string         `json:"next,omitempty"`
}

type takeoverPosition struct {
	Filter  string    `json:"filter"`
	Expires time.Time `json:"expires"`
	ID      string    `json:"id"`
}

func takeoverQueuePosition(actor identity.Scope, member identity.Membership, q Query) (takeoverPosition, error) {
	keys := []string{actor.Tenant, actor.Project, actor.Principal, string(member.Role), q.Account, q.Region, string(q.Kind)}
	hash := sha256.Sum256([]byte(strings.Join(keys, "\x00")))
	filter := base64.RawURLEncoding.EncodeToString(hash[:])
	if q.Cursor == "" {
		return takeoverPosition{Filter: filter}, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(q.Cursor)
	var pos takeoverPosition
	if err != nil || json.Unmarshal(raw, &pos) != nil || pos.Filter != filter || pos.Expires.IsZero() ||
		pos.Expires.Year() < 1 || pos.ID == "" || len(pos.ID) > 128 || !validInventoryText(pos.ID) {
		return takeoverPosition{}, ErrInvalidQuery
	}
	return pos, nil
}

func (s Store) ListPendingTakeovers(ctx context.Context, token string, q Query) (PendingTakeoverPage, error) {
	if !validTakeoverListQuery(q) {
		return PendingTakeoverPage{}, ErrInvalidQuery
	}
	var page PendingTakeoverPage
	err := s.readTakeovers(ctx, token, identity.Scope{Tenant: q.Tenant, Project: q.Project}, func(tx *sql.Tx, actor identity.Scope, member identity.Membership) error {
		pos, err := takeoverQueuePosition(actor, member, q)
		if err != nil {
			return err
		}
		page, err = readPendingTakeoverPage(ctx, tx, actor, member.Role == "approver", q, pos)
		return err
	})
	return page, err
}

func validTakeoverListQuery(q Query) bool {
	if q.Limit < 1 || q.Limit > 200 || len(q.Cursor) > 1024 || q.Search != "" ||
		len(q.Account) > 256 || len(q.Region) > 256 || !validInventoryText(q.Account) || !validInventoryText(q.Region) ||
		(q.Kind != "" && q.Kind != provider.Instance && !SupportsAssetKindManagement(q.Kind)) {
		return false
	}
	return true
}

func (s Store) readTakeovers(ctx context.Context, token string, scope identity.Scope, query func(*sql.Tx, identity.Scope, identity.Membership) error) error {
	return dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, member, err := authorizeAssetViewer(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if member.Role != "approver" && member.Role != "admin" {
			return identity.ErrForbidden
		}
		return query(tx, actor, member)
	})
}

const takeoversWithAsset = `FROM cmp_asset_management_takeovers AS r
	JOIN cmp_inventory_scopes AS s ON (s.tenant_id,s.scope_id)=(r.tenant_id,r.scope_id)
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(s.tenant_id,s.account_id)
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(r.scope_id,r.external_id)
	LEFT JOIN cmp_asset_management_modes AS asset_mode ON s.kind<>'instance'
		AND (asset_mode.scope_id,asset_mode.external_id)=(r.scope_id,r.external_id)
	LEFT JOIN cmp_instance_power_management AS instance_mode ON s.kind='instance'
		AND (instance_mode.scope_id,instance_mode.external_id)=(r.scope_id,r.external_id)` + inventoryOwnershipJoins

const liveTakeoverBinding = activeTakeoverRequester + `
	AND (` + projectCanReadAccount + `) AND (` + projectedOwner + `)=$2 AND (` + ownershipSource + `)<>'pending'
	AND (r.ownership_revision,r.credential_revision,r.mode_revision)=(` + projectedRevision + `,a.credential_revision,
		COALESCE(asset_mode.revision,instance_mode.revision,0))
	AND a.mode IN ('read_only','write_enabled') AND o.removed_at IS NULL AND o.missing_generation IS NULL
	AND (s.kind<>'snapshot' OR (parent.scope_id IS NOT NULL AND o.deletion_confirmed_at IS NULL AND s.credential_revision=a.credential_revision))`

const pendingTakeoverQueueSQL = `SELECT r.request_id,r.mode,r.coverage,r.status,r.expires_at,
	s.account_id,s.region,s.kind,r.external_id,o.name,r.requester_id,r.created_at ` + takeoversWithAsset + `
	WHERE (r.tenant_id,r.project_id)=($1,$2) AND r.status='pending' AND r.expires_at>statement_timestamp()
	AND CASE WHEN $3::boolean THEN r.requester_id<>$4 ELSE r.requester_id=$4 END
	AND ($5='' OR s.account_id=$5) AND ($6='' OR s.region=$6) AND ($7='' OR s.kind=$7)
	AND (r.expires_at,r.request_id)>($8,$9) AND ` + liveTakeoverBinding + `
	ORDER BY r.expires_at,r.request_id LIMIT $10`

func readPendingTakeoverPage(ctx context.Context, tx *sql.Tx, actor identity.Scope, approver bool, q Query, pos takeoverPosition) (PendingTakeoverPage, error) {
	rows, err := tx.QueryContext(ctx, pendingTakeoverQueueSQL, actor.Tenant, actor.Project, approver, actor.Principal,
		q.Account, q.Region, q.Kind, pos.Expires, pos.ID, q.Limit+1)
	if err != nil {
		return PendingTakeoverPage{}, err
	}
	defer func() { _ = rows.Close() }()
	page := PendingTakeoverPage{Items: make([]TakeoverItem, 0, q.Limit)}
	for rows.Next() {
		var item TakeoverItem
		if err := rows.Scan(&item.ID, &item.Mode, &item.Coverage, &item.Status, &item.ExpiresAt, &item.Account,
			&item.Region, &item.Kind, &item.AssetID, &item.Name, &item.Requester, &item.CreatedAt); err != nil {
			return PendingTakeoverPage{}, err
		}
		if len(page.Items) == q.Limit {
			last := page.Items[q.Limit-1]
			raw, err := json.Marshal(takeoverPosition{Filter: pos.Filter, Expires: last.ExpiresAt.UTC(), ID: last.ID})
			if err != nil {
				return PendingTakeoverPage{}, err
			}
			page.Next = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
