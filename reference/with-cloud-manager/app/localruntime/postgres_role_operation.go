package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

const (
	postgresRoleKind    = "site-postgres-role"
	postgresRoleCreated = "role_created"
	maxPostgresRoles    = 8
)

var postgresManagedRole = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func validPostgresManagedRole(name string) bool {
	return postgresManagedRole.MatchString(name) && !strings.HasPrefix(name, "pg_") && name != "public"
}

func validPostgresManagedRoles(roles []string) bool {
	if len(roles) > maxPostgresRoles {
		return false
	}
	seen := make(map[string]bool, len(roles))
	for _, role := range roles {
		if !validPostgresManagedRole(role) || seen[role] {
			return false
		}
		seen[role] = true
	}
	return true
}

func postgresRolePlan(instance, generation, role string) OperationPlan {
	plan := OperationPlan{Kind: postgresRoleKind, Target: instance, Action: "create-role", Resource: role,
		Generation: generation, ArtifactSHA256: generation}
	plan.SHA256 = digest([]byte(strings.Join([]string{plan.Kind, plan.Target, plan.Action, plan.Resource, plan.Generation}, "\x00")))
	return plan
}

func (p OperationPlan) validPostgresRole() bool {
	return protectionScheduleName.MatchString(p.Target) && validPostgresManagedRole(p.Resource) && validSHA(p.Generation) &&
		p == postgresRolePlan(p.Target, p.Generation, p.Resource)
}

const postgresRoleCatalogSQL = `
SELECT pg_catalog.json_build_object(
    'system_identifier',ctl.system_identifier::text,
    'roles',COALESCE((
        SELECT pg_catalog.json_agg(candidate.name ORDER BY candidate.name COLLATE "C")
        FROM pg_catalog.json_array_elements_text(:'roles'::json) AS candidate(name)
        WHERE pg_catalog.current_setting('fsync')='on'
          AND NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname::text=candidate.name)
    ),'[]'::json)
)
FROM pg_catalog.pg_control_system() ctl
WHERE pg_catalog.current_setting('server_version_num')::integer>=160000
  AND NOT pg_catalog.pg_is_in_recovery()
  AND EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname=current_user AND rolcreaterole AND NOT rolsuper)
`

func postgresCreatableRoles(ctx context.Context, source postgresInventorySource) ([]OperationPlan, error) {
	if len(source.CreatableRoles) == 0 {
		return nil, nil
	}
	roles, err := json.Marshal(source.CreatableRoles)
	if err != nil {
		return nil, err
	}
	raw, err := runPostgresInventoryQuery(ctx, source, postgresRoleCatalogSQL, "roles="+string(roles))
	if err != nil {
		return nil, err
	}
	var result struct {
		SystemID string   `json:"system_identifier"`
		Roles    []string `json:"roles"`
	}
	if err := decodePostgresInventoryQuery(raw, &result); err != nil || result.SystemID != source.SystemID ||
		result.Roles == nil || !validPostgresManagedRoles(result.Roles) {
		return nil, errors.Join(errObservation, err)
	}
	var plans []OperationPlan
	for _, role := range result.Roles {
		if !slices.Contains(source.CreatableRoles, role) {
			return nil, errObservation
		}
		plans = append(plans, postgresRolePlan(source.Name, source.generation(), role))
	}
	return plans, nil
}

const postgresWriteTransactionSQL = `
BEGIN READ WRITE;
SELECT pg_catalog.set_config('synchronous_commit', CASE
    WHEN pg_catalog.current_setting('synchronous_commit') IN ('off','local','remote_write') THEN 'on'
    ELSE pg_catalog.current_setting('synchronous_commit') END, true) AS commit_mode \gset
`

const postgresCreateRoleSQL = postgresWriteTransactionSQL + `
SELECT EXISTS(
    SELECT FROM pg_catalog.pg_control_system() ctl
    WHERE ctl.system_identifier::text=:'system_id'
      AND pg_catalog.current_setting('server_version_num')::integer>=160000
      AND pg_catalog.current_setting('fsync')='on'
      AND NOT pg_catalog.pg_is_in_recovery()
      AND EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname=current_user AND rolcreaterole AND NOT rolsuper)
      AND NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname::text=:'role')
) AS eligible \gset
\if :eligible
CREATE ROLE :"role" NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
COMMENT ON ROLE :"role" IS :'marker';
COMMIT;
SELECT 'committed';
\else
ROLLBACK;
SELECT 'not_sent';
\endif
`

const postgresRoleResultSQL = `
SELECT pg_catalog.json_build_object('created',EXISTS (
    SELECT FROM pg_catalog.pg_control_system() ctl CROSS JOIN pg_catalog.pg_roles r
    WHERE ctl.system_identifier::text=:'system_id' AND NOT pg_catalog.pg_is_in_recovery() AND r.rolname::text=:'role'
      AND pg_catalog.current_setting('fsync')='on'
      AND NOT r.rolcanlogin AND NOT r.rolinherit AND NOT r.rolsuper AND NOT r.rolcreatedb
      AND NOT r.rolcreaterole AND NOT r.rolreplication AND NOT r.rolbypassrls AND r.rolconnlimit=-1
      AND pg_catalog.shobj_description(r.oid,'pg_authid')=:'marker'
))
`

func runPostgresRoleOperation(ctx context.Context, cfg collectorConfig, journalScope string, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	p := op.Plan
	if !p.validPostgresRole() {
		return "", false, operationError("plan", ErrConflict)
	}
	for _, source := range cfg.PostgresInventorySources {
		if source.Name == p.Target && source.generation() == p.Generation && slices.Contains(source.CreatableRoles, p.Resource) {
			return executePostgresRole(ctx, source, journalScope, op, execute, authorize)
		}
	}
	return "", false, operationError("profile", ErrMissing)
}

func executePostgresRole(ctx context.Context, source postgresInventorySource, journalScope string, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	variables := []string{"role=" + op.Plan.Resource, "system_id=" + source.SystemID,
		"marker=plumego-role:" + digest([]byte(strings.Join([]string{journalScope, op.ID, op.Plan.SHA256}, "\x00")))}
	if execute {
		plans, err := postgresCreatableRoles(ctx, source)
		if err != nil || !slices.Contains(plans, op.Plan) {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		if authorize == nil {
			return "", false, operationError("authorization", ErrConflict)
		}
		if err := authorize(ctx); err != nil {
			return "", false, operationError("authorization", err)
		}
		output, writeErr := runPostgresMutation(ctx, source, postgresCreateRoleSQL, variables...)
		if writeErr == nil && strings.TrimSpace(string(output)) == "not_sent" {
			return "", false, operationError("database_precondition", ErrConflict)
		}
		if writeErr != nil || strings.TrimSpace(string(output)) != "committed" {
			return "", true, operationError("database_write", errors.Join(ErrConflict, writeErr))
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	raw, err := runPostgresInventoryQuery(ctx, source, postgresRoleResultSQL, variables...)
	var result struct {
		Created bool `json:"created"`
	}
	if err == nil {
		err = decodePostgresInventoryQuery(raw, &result)
	}
	if err != nil || !result.Created {
		return "", execute, operationError("readback", errors.Join(ErrConflict, err))
	}
	return postgresRoleCreated, execute, nil
}
