package cmdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	dbutil "github.com/birdordev/plumego/store/db"
)

const MaxChangePage = 100

var (
	ErrChangeGap    = errors.New("CMDB changes are unavailable for the next publication; rebuild the consumer baseline from the mirror")
	ErrChangeCursor = errors.New("invalid CMDB generation checkpoint or change cursor")
)

type ChangeQuery struct {
	AfterGeneration int64
	AfterChange     int64
	Limit           int
}

func (q ChangeQuery) Valid() bool {
	return q.AfterGeneration >= 0 && q.AfterChange >= 0 && q.Limit >= 1 && q.Limit <= MaxChangePage
}

type MirrorChange struct {
	AssetKey
	Sequence int64           `json:"sequence,string"`
	Action   string          `json:"action"`
	Asset    json.RawMessage `json:"asset,omitempty"`
}

type ChangePage struct {
	Project
	AfterGeneration int64          `json:"after_generation,string"`
	Publication     *Receipt       `json:"publication,omitempty"`
	Changes         []MirrorChange `json:"changes"`
	NextAfterChange string         `json:"next_after_change,omitempty"`
}

func (s Store) Changes(ctx context.Context, key MirrorKey, q ChangeQuery) (ChangePage, error) {
	if !q.Valid() {
		return ChangePage{}, ErrChangeCursor
	}
	page := ChangePage{Project: key.Scope, AfterGeneration: q.AfterGeneration, Changes: make([]MirrorChange, 0, q.Limit)}
	scope := []any{key.Source, key.Scope.Tenant, key.Scope.Project}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if q.AfterGeneration != 0 {
			if err := requireMirrorPosition(ctx, tx, `SELECT EXISTS (SELECT 1 FROM cmp_cmdb_reconciliations
				WHERE (source_url,tenant_id,project_id,generation)=($1,$2,$3,$4))`, append(scope, q.AfterGeneration)); err != nil {
				return err
			}
		}
		next, err := scanReceipt(tx.QueryRowContext(ctx, `SELECT `+receiptColumns+`
			FROM cmp_cmdb_reconciliations WHERE (source_url,tenant_id,project_id)=($1,$2,$3)
				AND generation>$4 ORDER BY generation LIMIT 1`, append(scope, q.AfterGeneration)...), key.Scope)
		if errors.Is(err, sql.ErrNoRows) {
			if q.AfterChange != 0 {
				return ErrChangeCursor
			}
			return nil
		}
		if err != nil {
			return err
		}
		if !next.ChangesAvailable {
			return ErrChangeGap
		}
		page.Publication = &next
		return readMirrorChangePage(ctx, tx, scope, q, &page)
	})
	if err != nil {
		return ChangePage{}, err
	}
	return page, nil
}

func requireMirrorPosition(ctx context.Context, tx *sql.Tx, query string, args []any) error {
	var found bool
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&found); err != nil {
		return err
	}
	if !found {
		return ErrChangeCursor
	}
	return nil
}

func readMirrorChangePage(ctx context.Context, tx *sql.Tx, scope []any, q ChangeQuery, page *ChangePage) (retErr error) {
	args := append(scope, page.Publication.Generation, q.AfterChange)
	if q.AfterChange != 0 {
		if err := requireMirrorPosition(ctx, tx, `SELECT EXISTS (SELECT 1 FROM cmp_cmdb_asset_changes
			WHERE (source_url,tenant_id,project_id,generation,change_id)=($1,$2,$3,$4,$5))`, args); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT change_id,action,account_id,region,kind,asset_id,asset
		FROM cmp_cmdb_asset_changes WHERE (source_url,tenant_id,project_id,generation)=($1,$2,$3,$4)
			AND change_id>$5 ORDER BY change_id LIMIT $6`, append(args, q.Limit+1)...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(page.Changes) == q.Limit {
			page.NextAfterChange = strconv.FormatInt(page.Changes[q.Limit-1].Sequence, 10)
			break
		}
		var change MirrorChange
		var asset []byte
		if err := rows.Scan(&change.Sequence, &change.Action, &change.Account, &change.Region, &change.Kind, &change.ID, &asset); err != nil {
			return err
		}
		change.Asset = asset
		page.Changes = append(page.Changes, change)
	}
	return rows.Err()
}
