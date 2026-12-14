package localruntime

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const WorkspaceOperationHistoryMigration = "0439_local_workspace_operation_history"
const workspaceOperationHistoryLimit = 50

type workspaceOperationHistoryQuery struct {
	Workspace, Action, Status, Search, After string
}

type workspaceOperationHistoryPage struct {
	Items []workspaceOperationHistoryEntry `json:"items"`
	Next  string                           `json:"next,omitempty"`
}

type workspaceOperationHistoryEntry struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Action       string    `json:"action"`
	Source       string    `json:"source,omitempty"`
	Resource     string    `json:"resource"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	ReceiptState string    `json:"receipt_state,omitempty"`
}

type workspaceOperationHistoryCursor struct {
	CreatedAt   *time.Time `json:"at"`
	ID          string     `json:"id"`
	Fingerprint string     `json:"scope"`
}

func (q workspaceOperationHistoryQuery) cursor(scope identity.Scope, connector string) (workspaceOperationHistoryCursor, error) {
	fingerprint := digest([]byte(strings.Join([]string{
		scope.Tenant, scope.Project, connector, q.Workspace, q.Action, q.Status, q.Search,
	}, "\x00")))
	if q.After == "" {
		return workspaceOperationHistoryCursor{Fingerprint: fingerprint}, nil
	}
	var cursor workspaceOperationHistoryCursor
	raw, err := base64.RawURLEncoding.DecodeString(q.After)
	if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.CreatedAt == nil || cursor.CreatedAt.IsZero() ||
		cursor.Fingerprint != fingerprint || !validLabel.MatchString(cursor.ID) {
		return workspaceOperationHistoryCursor{}, ErrInvalid
	}
	return cursor, nil
}

func (s Store) workspaceOperationHistory(ctx context.Context, token string, scope identity.Scope, connector string,
	query workspaceOperationHistoryQuery,
) (workspaceOperationHistoryPage, error) {
	page := workspaceOperationHistoryPage{Items: make([]workspaceOperationHistoryEntry, 0, workspaceOperationHistoryLimit)}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) (retErr error) {
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Execute)
		if err != nil {
			return err
		}
		if member.Role != "admin" {
			if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, query.Workspace); err != nil {
				return err
			}
		}
		if _, err := readConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		cursor, err := query.cursor(scope, connector)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, migrations.LocalWorkspaceOperationHistory(), scope.Tenant, scope.Project, connector,
			query.Workspace, query.Action, query.Status, query.Search, cursor.CreatedAt, cursor.ID, workspaceOperationHistoryLimit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == workspaceOperationHistoryLimit {
				last := page.Items[len(page.Items)-1]
				cursor.CreatedAt, cursor.ID = &last.CreatedAt, last.ID
				raw, err := json.Marshal(cursor)
				if err != nil {
					return err
				}
				page.Next = base64.RawURLEncoding.EncodeToString(raw)
				break
			}
			var item workspaceOperationHistoryEntry
			if err := rows.Scan(&item.ID, &item.Kind, &item.Action, &item.Source, &item.Resource,
				&item.Status, &item.CreatedAt, &item.ReceiptState); err != nil {
				return err
			}
			item.CreatedAt = item.CreatedAt.UTC()
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	return page, err
}
