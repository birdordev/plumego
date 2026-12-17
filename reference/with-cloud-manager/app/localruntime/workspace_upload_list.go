package localruntime

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/internal/identity"
)

type workspaceUploadDraft struct {
	Manifest   WorkspaceUploadManifest `json:"manifest"`
	NextOffset int64                   `json:"next_offset"`
	ExpiresAt  time.Time               `json:"expires_at"`
}

func listWorkspaceUploads(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.ContentLength != 0 || len(query) != 2 || len(query["workspace"]) != 1 || len(query["generation"]) != 1 {
		return nil, ErrInvalid
	}
	name, generation := query.Get("workspace"), query.Get("generation")
	if !validLabel.MatchString(name) || !validSHA(generation) {
		return nil, ErrInvalid
	}

	items := make([]workspaceUploadDraft, 0)
	err = store.read(ctx, req.token, req.scope, func(tx *sql.Tx, actor identity.Scope) (retErr error) {
		member, err := checkWorkspaceWriter(ctx, tx, actor, req.id, name)
		if err != nil {
			return err
		}
		// 只读快照内同时核对申请人、成员版本、站点密钥和当前路径策略。
		rows, err := tx.QueryContext(ctx, `SELECT u.upload_id,u.manifest,u.next_offset,u.expires_at,u.site_key,
 w.write_paths->$4::text,(`+workspaceCatalogScopes+`->$4::text)
 FROM cmp_local_workspace_uploads u
 JOIN cmp_local_workspace_catalogs w USING (tenant_id,project_id,connector_id)
 JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
 WHERE (u.tenant_id,u.project_id,u.connector_id)=($1,$2,$3)
 AND u.manifest->>'workspace'=$4 AND u.manifest->>'generation'=$5
 AND u.requester=$7 AND u.requester_revision=$8
 AND NOT u.submitted AND u.expires_at>statement_timestamp()
 AND u.site_key=(`+workspaceCatalogWriteKey+`) AND `+workspaceSiteKeyCondition+` AND `+workspaceActionCondition+`
 ORDER BY u.expires_at DESC,u.upload_id`, actor.Tenant, actor.Project, req.id, name, generation, "upload", actor.Principal, member.Revision)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var draft workspaceUploadDraft
			var id, key string
			var raw, paths, read []byte
			if err := rows.Scan(&id, &raw, &draft.NextOffset, &draft.ExpiresAt, &key, &paths, &read); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &draft.Manifest); err != nil {
				return err
			}
			decoded, err := base64.StdEncoding.DecodeString(key)
			if err != nil {
				return err
			}
			m := draft.Manifest
			if !m.valid() || m.ID != id || m.KeySHA256 != digest(decoded) || draft.NextOffset < 0 || draft.NextOffset > m.Size {
				return ErrConflict
			}
			policy, err := decodeWorkspaceOperationPaths(paths, read)
			if err != nil {
				return err
			}
			if policy.allowsPlan(OperationPlan{Action: "upload", Target: name, Generation: generation, Resource: m.Path}) {
				items = append(items, draft)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items}, nil
}
