package identity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
)

const IdentityInstallMigration = "0186_identity_install"

var (
	ErrIdentityInstallInvalid  = errors.New("invalid tenant, project or human identity configuration")
	ErrIdentityInstallConflict = errors.New("existing project or identity conflicts with provisioning")
	ErrIdentityTenantMissing   = errors.New("tenant not found")
)

type IdentityInstallInput struct {
	Tenant, Project, Principal, Issuer, Subject string
}

type IdentityInstallResult struct {
	Tenant    string `json:"tenant"`
	Project   string `json:"project,omitempty"`
	Principal string `json:"principal"`
	Created   bool   `json:"created"`
}

type IdentityInstaller struct{ db *sql.DB }

func NewIdentityInstaller(db *sql.DB) IdentityInstaller { return IdentityInstaller{db: db} }

func MigrateIdentityInstall(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, IdentityInstallMigration)
}

func validInstallInput(input IdentityInstallInput) bool {
	if !accountIdentifier.MatchString(input.Tenant) || !accountIdentifier.MatchString(input.Principal) ||
		len(input.Issuer) > 1024 || !ValidBrowserIdentityValue(input.Subject) {
		return false
	}
	issuer, err := url.Parse(input.Issuer)
	return err == nil && issuer.Scheme == "https" && issuer.Hostname() != "" && issuer.User == nil &&
		issuer.RawQuery == "" && !issuer.ForceQuery && issuer.Fragment == "" && issuer.Opaque == "" && issuer.RawPath == ""
}

func lockInstallTenant(ctx context.Context, tx *sql.Tx, tenant string) error {
	// Serialize install requests for the same tenant so the runtime foreign-key check can still take a key-share lock.
	var locked int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM cmp_tenants WHERE tenant_id=$1 FOR NO KEY UPDATE`, tenant).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIdentityTenantMissing
	}
	return err
}

func matchingHuman(ctx context.Context, tx *sql.Tx, input IdentityInstallInput) (bool, bool, error) {
	var same, active bool
	err := tx.QueryRowContext(ctx, `SELECT kind='human' AND (issuer,subject)=($3,$4), active
		FROM cmp_principals WHERE (tenant_id,principal_id)=($1,$2) FOR SHARE`,
		input.Tenant, input.Principal, input.Issuer, input.Subject).Scan(&same, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return same, active, err
}

func provisionHuman(ctx context.Context, tx *sql.Tx, input IdentityInstallInput) (bool, error) {
	var principal string
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_principals
		(tenant_id,principal_id,kind,issuer,subject) VALUES ($1,$2,'human',$3,$4)
		ON CONFLICT DO NOTHING RETURNING principal_id`, input.Tenant, input.Principal, input.Issuer, input.Subject).Scan(&principal)
	if !errors.Is(err, sql.ErrNoRows) {
		return err == nil, err
	}
	same, active, err := matchingHuman(ctx, tx, input)
	if err != nil {
		return false, err
	}
	if !same || !active {
		return false, ErrIdentityInstallConflict
	}
	return false, nil
}

func (s IdentityInstaller) Bootstrap(ctx context.Context, input IdentityInstallInput) (IdentityInstallResult, error) {
	if !validInstallInput(input) || !accountIdentifier.MatchString(input.Project) {
		return IdentityInstallResult{}, ErrIdentityInstallInvalid
	}
	result := IdentityInstallResult{Tenant: input.Tenant, Project: input.Project, Principal: input.Principal}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ($1) ON CONFLICT DO NOTHING`, input.Tenant); err != nil {
			return err
		}
		if err := lockInstallTenant(ctx, tx, input.Tenant); err != nil {
			return err
		}
		var project string
		err := tx.QueryRowContext(ctx, `INSERT INTO cmp_projects (tenant_id,project_id) VALUES ($1,$2)
			ON CONFLICT DO NOTHING RETURNING project_id`, input.Tenant, input.Project).Scan(&project)
		if errors.Is(err, sql.ErrNoRows) {
			return recognizeBootstrap(ctx, tx, input)
		}
		if err != nil {
			return err
		}
		if _, err := provisionHuman(ctx, tx, input); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			VALUES ($1,$2,$3,'admin')`, input.Tenant, input.Project, input.Principal); err != nil {
			return err
		}
		result.Created = true
		return recordBootstrap(ctx, tx, input)
	})
	if err != nil {
		return IdentityInstallResult{}, err
	}
	return result, nil
}

func recognizeBootstrap(ctx context.Context, tx *sql.Tx, input IdentityInstallInput) error {
	var original string
	digest := installBinding(input)
	err := tx.QueryRowContext(ctx, `SELECT principal_id FROM cmp_identity_install_records
		WHERE (tenant_id,action,subject_id)=($1,'bootstrap-project',$2) AND binding_hash=$3`,
		input.Tenant, input.Project, digest[:]).Scan(&original)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && original != input.Principal) {
		return ErrIdentityInstallConflict
	}
	if err != nil {
		return err
	}
	same, _, err := matchingHuman(ctx, tx, input)
	if err == nil && !same {
		return ErrIdentityInstallConflict
	}
	return err
}

func installBinding(input IdentityInstallInput) [sha256.Size]byte {
	return sha256.Sum256([]byte(input.Issuer + "\x00" + input.Subject))
}

func recordBootstrap(ctx context.Context, tx *sql.Tx, input IdentityInstallInput) error {
	digest := installBinding(input)
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_identity_install_records
		(tenant_id,action,subject_id,principal_id,binding_hash) VALUES ($1,'bootstrap-project',$2,$3,$4)`,
		input.Tenant, input.Project, input.Principal, digest[:]); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'project_access','bootstrap-project',$2,'project','',$3,1,clock_timestamp())`,
		input.Tenant, input.Project, input.Principal)
	return err
}

func (s IdentityInstaller) RegisterHuman(ctx context.Context, input IdentityInstallInput) (IdentityInstallResult, error) {
	if !validInstallInput(input) || input.Project != "" {
		return IdentityInstallResult{}, ErrIdentityInstallInvalid
	}
	result := IdentityInstallResult{Tenant: input.Tenant, Principal: input.Principal}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		if err := lockInstallTenant(ctx, tx, input.Tenant); err != nil {
			return err
		}
		created, err := provisionHuman(ctx, tx, input)
		if err != nil || !created {
			return err
		}
		result.Created = true
		digest := installBinding(input)
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_identity_install_records
			(tenant_id,action,subject_id,principal_id,binding_hash) VALUES ($1,'register-human',$2,$2,$3)`,
			input.Tenant, input.Principal, digest[:])
		return err
	})
	if err != nil {
		return IdentityInstallResult{}, err
	}
	return result, nil
}
