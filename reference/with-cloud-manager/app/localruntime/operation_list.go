package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"

	"with-cloud-manager/internal/identity"
)

type OperationPage struct {
	Items []Operation `json:"items"`
	Next  string      `json:"next,omitempty"`
}

func (s Store) ListOperations(ctx context.Context, token string, scope identity.Scope, id, after string) (OperationPage, error) {
	const limit = 50
	page := OperationPage{Items: make([]Operation, 0, limit)}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+operationFields+` FROM cmp_local_operations`+operationScope+
			` AND operation_id>$4 ORDER BY operation_id LIMIT $5`, scope.Tenant, scope.Project, id, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = page.Items[limit-1].ID
				break
			}
			op, err := scanOperation(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, op)
		}
		return rows.Err()
	})
	return page, err
}

func listOperations(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	after := values.Get("after")
	if r.ContentLength != 0 || err != nil || len(values) > 1 ||
		(len(values) == 1 && (len(values["after"]) != 1 || !validLabel.MatchString(after))) {
		return nil, ErrInvalid
	}
	return store.ListOperations(ctx, req.token, req.scope, req.id, after)
}
