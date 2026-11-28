package identity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
)

const MaxServiceCredentialTTL = 90 * 24 * 60 * 60

var serviceCredentialID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type ProjectCredentialInput struct {
	Digest     string `json:"sha256"`
	TTLSeconds int    `json:"ttl_seconds"`
	Replaces   string `json:"replaces,omitempty"`
}

type ProjectCredential struct {
	ID        string     `json:"id"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	Status    string     `json:"status"`
}

type ProjectCredentialPage struct {
	Items []ProjectCredential `json:"items"`
	Next  string              `json:"next,omitempty"`
}

const projectCredentialSelect = `SELECT c.credential_id,c.created_at,t.expires_at,t.revoked_at,
	CASE WHEN t.revoked_at IS NOT NULL THEN 'revoked'
	     WHEN t.expires_at<=statement_timestamp() THEN 'expired' ELSE 'active' END
	FROM cmp_project_service_credentials AS c
	JOIN cmp_service_tokens AS t USING (tenant_id,principal_id,token_hash)
	WHERE (c.tenant_id,c.project_id,c.principal_id)=($1,$2,$3)`

func scanProjectCredential(row interface{ Scan(...any) error }) (ProjectCredential, error) {
	var credential ProjectCredential
	err := row.Scan(&credential.ID, &credential.CreatedAt, &credential.ExpiresAt, &credential.RevokedAt, &credential.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectCredential{}, ErrProjectCredentialMissing
	}
	return credential, err
}

func (s ProjectMembers) ListServiceCredentials(ctx context.Context, token string, scope Scope, principal, after string, limit int) (ProjectCredentialPage, error) {
	if limit < 1 || limit > 100 || (after != "" && !serviceCredentialID.MatchString(after)) {
		return ProjectCredentialPage{}, ErrProjectMemberInvalid
	}
	page := ProjectCredentialPage{Items: make([]ProjectCredential, 0, limit)}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if _, err := projectMemberAdmin(ctx, tx, token, scope); err != nil {
			return err
		}
		if _, err := serviceAccountActive(ctx, tx, scope, principal); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, projectCredentialSelect+`
			AND (NULLIF($4,'') IS NULL OR c.credential_id>NULLIF($4,'')::uuid)
			ORDER BY c.credential_id LIMIT $5`, scope.Tenant, scope.Project, principal, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = page.Items[limit-1].ID
				break
			}
			credential, err := scanProjectCredential(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, credential)
		}
		return rows.Err()
	})
	return page, err
}

func (s ProjectMembers) IssueServiceCredential(ctx context.Context, token string, scope Scope, principal string, input ProjectCredentialInput) (ProjectCredential, error) {
	digest, err := hex.DecodeString(input.Digest)
	if err != nil || len(digest) != sha256.Size || input.TTLSeconds < 60 || input.TTLSeconds > MaxServiceCredentialTTL ||
		(input.Replaces != "" && !serviceCredentialID.MatchString(input.Replaces)) {
		return ProjectCredential{}, ErrProjectMemberInvalid
	}
	var credential ProjectCredential
	err = dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := lockProjectMemberAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		active, err := serviceAccountActive(ctx, tx, actor, principal)
		if err != nil {
			return err
		}
		// A retried request after a lost response can recover the credential ID, and rotation does not revoke twice.
		credential, err = scanProjectCredential(tx.QueryRowContext(ctx, projectCredentialSelect+`
			AND c.token_hash=$4 AND c.ttl_seconds=$5 AND c.replaces IS NOT DISTINCT FROM NULLIF($6,'')::uuid`,
			actor.Tenant, actor.Project, principal, digest, input.TTLSeconds, input.Replaces))
		if !errors.Is(err, ErrProjectCredentialMissing) {
			return err
		}
		if !active {
			return ErrProjectServiceConflict
		}
		if input.Replaces != "" {
			if _, err := revokeServiceCredential(ctx, tx, actor, principal, input.Replaces, true); err != nil {
				return err
			}
		}
		credential, err = insertServiceCredential(ctx, tx, actor, principal, digest, input)
		return err
	})
	if err != nil {
		return ProjectCredential{}, err
	}
	return credential, nil
}

func insertServiceCredential(ctx context.Context, tx *sql.Tx, actor Scope, principal string, digest []byte, input ProjectCredentialInput) (ProjectCredential, error) {
	var inserted int
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,$2,$3,clock_timestamp()+$4::integer*interval '1 second')
		ON CONFLICT DO NOTHING RETURNING 1`, digest, actor.Tenant, principal, input.TTLSeconds).Scan(&inserted)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectCredential{}, ErrProjectServiceConflict
	}
	if err != nil {
		return ProjectCredential{}, err
	}
	var id string
	if err := tx.QueryRowContext(ctx, `INSERT INTO cmp_project_service_credentials
		(tenant_id,project_id,principal_id,token_hash,ttl_seconds,replaces)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,'')::uuid) RETURNING credential_id`,
		actor.Tenant, actor.Project, principal, digest, input.TTLSeconds, input.Replaces).Scan(&id); err != nil {
		return ProjectCredential{}, err
	}
	if err := recordProjectAccess(ctx, tx, actor, id, "issue-project-service-credential", "service-credential", principal, 0); err != nil {
		return ProjectCredential{}, err
	}
	return scanProjectCredential(tx.QueryRowContext(ctx, projectCredentialSelect+" AND c.credential_id=$4::uuid",
		actor.Tenant, actor.Project, principal, id))
}

func (s ProjectMembers) RevokeServiceCredential(ctx context.Context, token string, scope Scope, principal, id string) (ProjectCredential, error) {
	if !serviceCredentialID.MatchString(id) {
		return ProjectCredential{}, ErrProjectMemberInvalid
	}
	var credential ProjectCredential
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := lockProjectMemberAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		credential, err = revokeServiceCredential(ctx, tx, actor, principal, id, false)
		return err
	})
	if err != nil {
		return ProjectCredential{}, err
	}
	return credential, nil
}

func revokeServiceCredential(ctx context.Context, tx *sql.Tx, actor Scope, principal, id string, replace bool) (ProjectCredential, error) {
	args := []any{actor.Tenant, actor.Project, principal, id}
	current, err := scanProjectCredential(tx.QueryRowContext(ctx, projectCredentialSelect+" AND c.credential_id=$4::uuid FOR UPDATE OF t", args...))
	if err != nil {
		return ProjectCredential{}, err
	}
	if replace && current.Status != "active" {
		return ProjectCredential{}, ErrProjectServiceConflict
	}
	if current.Status == "revoked" {
		return current, nil
	}
	if err := tx.QueryRowContext(ctx, `UPDATE cmp_service_tokens AS t SET revoked_at=clock_timestamp()
		FROM cmp_project_service_credentials AS c
		WHERE (c.tenant_id,c.project_id,c.principal_id,c.credential_id)=($1,$2,$3,$4::uuid)
		  AND (t.tenant_id,t.principal_id,t.token_hash)=(c.tenant_id,c.principal_id,c.token_hash)
		RETURNING t.revoked_at`, args...).Scan(&current.RevokedAt); err != nil {
		return ProjectCredential{}, err
	}
	if !replace && current.Status == "active" {
		if err := requireProjectAdmin(ctx, tx, actor, ""); err != nil {
			return ProjectCredential{}, err
		}
	}
	current.Status = "revoked"
	return current, recordProjectAccess(ctx, tx, actor, id, "revoke-project-service-credential", "service-credential", principal, 0)
}
