package inventory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
)

const TakeoverHistoryMigration = "0248_takeover_history"

type TakeoverRecord struct {
	TakeoverItem
	Reviewer   string     `json:"reviewer,omitempty"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
}

type TakeoverHistoryPage struct {
	Items []TakeoverRecord `json:"items"`
	Next  string           `json:"next,omitempty"`
}

type takeoverHistoryPosition struct {
	Filter string    `json:"filter"`
	Time   time.Time `json:"time"`
	ID     string    `json:"id"`
}

func takeoverHistoryCursor(actor identity.Scope, member identity.Membership, q Query, status string) (takeoverHistoryPosition, error) {
	keys := []string{actor.Tenant, actor.Project, actor.Principal, string(member.Role), q.Account, q.Region, string(q.Kind), status}
	hash := sha256.Sum256([]byte(strings.Join(keys, "\x00")))
	filter := base64.RawURLEncoding.EncodeToString(hash[:])
	if q.Cursor == "" {
		return takeoverHistoryPosition{Filter: filter}, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(q.Cursor)
	var pos takeoverHistoryPosition
	if err != nil || json.Unmarshal(raw, &pos) != nil || pos.Filter != filter || pos.Time.IsZero() || pos.Time.Year() < 1 || !validTakeoverID(pos.ID) {
		return takeoverHistoryPosition{}, ErrInvalidQuery
	}
	return pos, nil
}

func ValidTakeoverHistoryStatus(status string) bool {
	switch status {
	case "", "approved", "rejected", "expired", "stale":
		return true
	default:
		return false
	}
}

func (s Store) ListTakeoverHistory(ctx context.Context, token string, q Query, status string) (TakeoverHistoryPage, error) {
	if !validTakeoverListQuery(q) || !ValidTakeoverHistoryStatus(status) {
		return TakeoverHistoryPage{}, ErrInvalidQuery
	}
	var page TakeoverHistoryPage
	err := s.readTakeovers(ctx, token, identity.Scope{Tenant: q.Tenant, Project: q.Project}, func(tx *sql.Tx, actor identity.Scope, member identity.Membership) error {
		pos, err := takeoverHistoryCursor(actor, member, q, status)
		if err != nil {
			return err
		}
		page, err = readTakeoverHistoryPage(ctx, tx, actor, member.Role == "approver", q, status, pos)
		return err
	})
	return page, err
}

func validTakeoverID(id string) bool {
	return id != "" && len(id) <= 128 && validInventoryText(id)
}

func (s Store) ReadTakeoverRecord(ctx context.Context, token string, scope identity.Scope, id string) (TakeoverRecord, error) {
	if !validTakeoverID(id) {
		return TakeoverRecord{}, ErrInvalidQuery
	}
	var record TakeoverRecord
	err := s.readTakeovers(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope, member identity.Membership) error {
		var err error
		record, err = scanTakeoverRecord(tx.QueryRowContext(ctx, takeoverHistorySelect+takeoverHistoryScope+` AND r.request_id=$5`,
			actor.Tenant, actor.Project, member.Role == "approver", actor.Principal, id))
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		return err
	})
	return record, err
}

const effectiveTakeoverStatus = `CASE WHEN r.status<>'pending' THEN r.status
	WHEN r.expires_at<=statement_timestamp() THEN 'expired'
	WHEN (` + liveTakeoverBinding + `) THEN 'pending' ELSE 'stale' END`

const historicalTakeoverAccount = `COALESCE(NULLIF(r.account_id,''),legacy.account_id,'')`
const historicalTakeoverRegion = `COALESCE(NULLIF(r.region,''),legacy.region,'')`
const historicalTakeoverKind = `COALESCE(NULLIF(r.resource_kind,''),legacy.resource_kind,'')`

const takeoverHistorySelect = `SELECT r.request_id,r.mode,r.coverage,display.status,r.expires_at,
	` + historicalTakeoverAccount + `,` + historicalTakeoverRegion + `,` + historicalTakeoverKind + `,
	r.external_id,r.asset_name,r.requester_id,r.created_at,COALESCE(r.reviewer_id,''),r.reviewed_at ` + takeoversWithAsset + `
	LEFT JOIN LATERAL (SELECT audit.account_id,audit.region,audit.resource_kind FROM cmp_project_audit AS audit
		WHERE r.account_id='' AND (audit.tenant_id,audit.project_id,audit.subject_id)=(r.tenant_id,r.project_id,r.request_id)
		AND audit.action='request-management-takeover' AND audit.category='approval'
		ORDER BY audit.occurred_at,audit.audit_id LIMIT 1) AS legacy ON true
	CROSS JOIN LATERAL (SELECT ` + effectiveTakeoverStatus + ` AS status) AS display`

const takeoverHistoryScope = ` WHERE (r.tenant_id,r.project_id)=($1,$2)
	AND ($3::boolean OR r.requester_id=$4)`

const takeoverHistorySQL = takeoverHistorySelect + takeoverHistoryScope + `
	AND display.status<>'pending' AND ($5='' OR display.status=$5)
	AND ($6='' OR ` + historicalTakeoverAccount + `=$6) AND ($7='' OR ` + historicalTakeoverRegion + `=$7)
	AND ($8='' OR ` + historicalTakeoverKind + `=$8)
	AND (r.created_at,r.request_id)<(COALESCE($9::timestamptz,'infinity'),$10)
	ORDER BY r.created_at DESC,r.request_id DESC LIMIT $11`

func scanTakeoverRecord(row interface{ Scan(...any) error }) (TakeoverRecord, error) {
	var item TakeoverRecord
	err := row.Scan(&item.ID, &item.Mode, &item.Coverage, &item.Status, &item.ExpiresAt, &item.Account,
		&item.Region, &item.Kind, &item.AssetID, &item.Name, &item.Requester, &item.CreatedAt, &item.Reviewer, &item.ReviewedAt)
	return item, err
}

func readTakeoverHistoryPage(ctx context.Context, tx *sql.Tx, actor identity.Scope, approver bool, q Query, status string,
	pos takeoverHistoryPosition) (TakeoverHistoryPage, error) {
	var before *time.Time
	if !pos.Time.IsZero() {
		before = &pos.Time
	}
	rows, err := tx.QueryContext(ctx, takeoverHistorySQL, actor.Tenant, actor.Project, approver, actor.Principal,
		status, q.Account, q.Region, q.Kind, before, pos.ID, q.Limit+1)
	if err != nil {
		return TakeoverHistoryPage{}, err
	}
	defer func() { _ = rows.Close() }()
	page := TakeoverHistoryPage{Items: make([]TakeoverRecord, 0, q.Limit)}
	for rows.Next() {
		if len(page.Items) == q.Limit {
			last := page.Items[q.Limit-1]
			raw, err := json.Marshal(takeoverHistoryPosition{Filter: pos.Filter, Time: last.CreatedAt.UTC(), ID: last.ID})
			if err != nil {
				return TakeoverHistoryPage{}, err
			}
			page.Next = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		item, err := scanTakeoverRecord(rows)
		if err != nil {
			return TakeoverHistoryPage{}, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
