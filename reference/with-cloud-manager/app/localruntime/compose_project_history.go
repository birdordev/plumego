package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
)

const composeProjectHistoryRoute = connectorRoute + "/compose-projects/:application/operations"

// Only Compose catalog plans have a verified, readable engine binding.
const composeHistoryManifest = `CASE WHEN plan->>'kind' IN ('compose','compose-volume')
	AND COALESCE(plan->>'manifest','') <> '' THEN (plan->>'manifest')::jsonb ELSE '{}'::jsonb END`
const composeHistoryScope = operationScope + `
	AND plan->>'kind' IN ('compose','compose-volume') AND (plan->>'target') COLLATE "C"=$4
	AND (` + composeHistoryManifest + `)#>>'{target,runtime}'=$5
	AND COALESCE((` + composeHistoryManifest + `)#>>'{resolved,engine_sha256}',
		(` + composeHistoryManifest + `)->>'engine_sha256')=$6`

type composeHistoryQuery struct {
	project, runtime, engine, before string
}

func readComposeProjectHistory(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if r.ContentLength != 0 || err != nil {
		return nil, ErrInvalid
	}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" || (key != "runtime" && key != "engine_sha256" && key != "before") {
			return nil, ErrInvalid
		}
	}
	query := composeHistoryQuery{project: router.Param(r, "application"), runtime: values.Get("runtime"),
		engine: values.Get("engine_sha256"), before: values.Get("before")}
	if !validLabel.MatchString(query.project) || (query.runtime != "docker" && query.runtime != "podman") || !validSHA(query.engine) {
		return nil, ErrInvalid
	}
	return store.composeProjectHistory(ctx, req.token, req.scope, req.id, query)
}

func (s Store) composeProjectHistory(ctx context.Context, token string, scope identity.Scope, connector string, query composeHistoryQuery) (OperationPage, error) {
	const limit = 50
	page := OperationPage{Items: make([]Operation, 0, limit)}
	fingerprint := digest([]byte(strings.Join([]string{scope.Tenant, scope.Project, connector, query.project, query.runtime, query.engine}, "\x00")))
	before := ""
	if query.before != "" {
		cursorScope, id, ok := strings.Cut(query.before, ".")
		if !ok || cursorScope != fingerprint || !validLabel.MatchString(id) {
			return page, ErrInvalid
		}
		before = id
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		args := []any{scope.Tenant, scope.Project, connector, query.project, query.runtime, query.engine}
		stmt := `SELECT ` + operationFields + ` FROM cmp_local_operations` + composeHistoryScope
		if before != "" {
			var anchor time.Time
			err := tx.QueryRowContext(ctx, `SELECT created_at FROM cmp_local_operations`+
				composeHistoryScope+` AND operation_id=$7`, append(args, before)...).Scan(&anchor)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalid
			}
			if err != nil {
				return err
			}
			stmt += ` AND (created_at,operation_id COLLATE "C")<($8,$9)`
			args = append(args, limit+1, anchor, before)
		} else {
			args = append(args, limit+1)
		}
		rows, err := tx.QueryContext(ctx, stmt+` ORDER BY created_at DESC,operation_id COLLATE "C" DESC LIMIT $7`, args...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = fingerprint + "." + page.Items[limit-1].ID
				break
			}
			item, err := scanOperation(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	return page, err
}

func composeProjectHistoryHints(hints map[string]openapi.Op, makeOp func(string, string, string, bool) openapi.Op) {
	op := makeOp("listLocalComposeProjectOperations", "200", "Read engine-bound Compose project operations newest first", false)
	op.Responses["400"] = openapi.Response{Description: "Invalid project, runtime, engine digest, or cursor"}
	op.Responses["404"] = openapi.Response{Description: "Connector does not exist"}
	op.Params = []openapi.Param{
		{Name: "runtime", In: "query", Required: true, Schema: openapi.String, Description: "Docker or Podman runtime"},
		{Name: "engine_sha256", In: "query", Required: true, Schema: openapi.String, Description: "Compose engine digest from the project inventory"},
		{Name: "before", In: "query", Schema: openapi.String, Description: "Cursor from the previous page"},
	}
	hints["GET "+composeProjectHistoryRoute] = op
}
