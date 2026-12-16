package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

const postgresMembershipKind = "site-postgres-membership"
const postgresMembershipGrant = "grant-membership"
const postgresMembershipRevoke = "revoke-membership"

type postgresMembershipTarget struct {
	Role   string `json:"role"`
	Member string `json:"member"`
}

func validPostgresMembershipTargets(targets []postgresMembershipTarget) bool {
	if len(targets) > maxPostgresRoles {
		return false
	}
	seen := make(map[postgresMembershipTarget]bool, len(targets))
	for _, target := range targets {
		if !validPostgresManagedRole(target.Role) || !validPostgresManagedRole(target.Member) ||
			target.Role == target.Member || seen[target] {
			return false
		}
		seen[target] = true
	}
	return true
}

type postgresMembershipBinding struct {
	RoleOID    uint32 `json:"role_oid"`
	MemberOID  uint32 `json:"member_oid"`
	GrantorOID uint32 `json:"grantor_oid"`
}

type postgresMembershipState struct {
	postgresMembershipTarget
	postgresMembershipBinding
	Any     bool `json:"any_edge"`
	Own     bool `json:"own_edge"`
	Managed bool `json:"managed_edge"`
}

func postgresMembershipPlan(source postgresInventorySource, target postgresMembershipTarget, binding string, action string) OperationPlan {
	plan := OperationPlan{Kind: postgresMembershipKind, Action: action, Target: source.Name, Resource: target.Role, Source: target.Member,
		Generation: source.generation(), Manifest: binding, ArtifactSHA256: source.generation()}
	plan.SHA256 = plan.postgresMembershipFingerprint()
	return plan
}

func (p OperationPlan) postgresMembershipFingerprint() string {
	return digest([]byte(strings.Join([]string{p.Kind, p.Action, p.Target, p.Resource, p.Source, p.Generation, p.Manifest}, "\x00")))
}

func (p OperationPlan) postgresMembershipBinding() (postgresMembershipBinding, bool) {
	var b postgresMembershipBinding
	if p.Kind != postgresMembershipKind || (p.Action != postgresMembershipGrant && p.Action != postgresMembershipRevoke) ||
		!protectionScheduleName.MatchString(p.Target) || !validPostgresManagedRole(p.Resource) || !validPostgresManagedRole(p.Source) ||
		!validSHA(p.Generation) || p.ArtifactSHA256 != p.Generation ||
		p.Origin != "" || p.Version != "" || p.Size != 0 || p.BaselineSHA256 != "" ||
		p.SHA256 != p.postgresMembershipFingerprint() || json.Unmarshal([]byte(p.Manifest), &b) != nil ||
		b.RoleOID == 0 || b.MemberOID == 0 || b.GrantorOID == 0 ||
		b.RoleOID == b.MemberOID || b.RoleOID == b.GrantorOID || b.MemberOID == b.GrantorOID || p.Resource == p.Source {
		return b, false
	}
	raw, err := json.Marshal(b)
	return b, err == nil && string(raw) == p.Manifest
}

const postgresMembershipStateQuery = `
WITH bindings AS (
    SELECT i.role, i.member, r.oid AS role_oid, m.oid AS member_oid, a.oid AS grantor_oid
    FROM pg_catalog.json_to_recordset(:'pairs'::json) AS i(role text, member text)
    JOIN pg_catalog.pg_roles r ON r.rolname::text=i.role
    JOIN pg_catalog.pg_roles m ON m.rolname::text=i.member
    JOIN pg_catalog.pg_roles a ON a.rolname=current_user
    WHERE NOT r.rolcanlogin AND NOT r.rolsuper AND NOT r.rolcreaterole
      AND NOT r.rolcreatedb AND NOT r.rolreplication AND NOT r.rolbypassrls
      AND NOT m.rolsuper AND NOT a.rolsuper AND a.oid NOT IN (r.oid,m.oid)
      AND EXISTS (SELECT FROM pg_catalog.pg_auth_members g WHERE g.roleid=r.oid AND g.member=a.oid AND g.admin_option)
), states AS (
    SELECT b.role,b.member,b.role_oid::bigint AS role_oid,b.member_oid::bigint AS member_oid,b.grantor_oid::bigint AS grantor_oid,
           EXISTS (SELECT FROM pg_catalog.pg_auth_members e WHERE e.roleid=b.role_oid AND e.member=b.member_oid) AS any_edge,
           e.grantor IS NOT NULL AS own_edge,
           COALESCE(NOT e.admin_option AND e.inherit_option AND NOT e.set_option,false) AS managed_edge
    FROM bindings b LEFT JOIN pg_catalog.pg_auth_members e
      ON (e.roleid,e.member,e.grantor)=(b.role_oid,b.member_oid,b.grantor_oid)
    WHERE pg_catalog.current_setting('fsync')='on'
      AND EXISTS (SELECT FROM pg_catalog.pg_class c
          WHERE c.oid=pg_catalog.to_regclass('plumego_role_ops.membership_receipts')
            AND c.relkind='r' AND c.relpersistence='p')
)
`

const postgresMembershipCatalogSQL = postgresMembershipStateQuery + `
SELECT pg_catalog.json_build_object(
    'system_identifier', ctl.system_identifier::text,
    'states', COALESCE((SELECT pg_catalog.json_agg(states ORDER BY role COLLATE "C",member COLLATE "C") FROM states),'[]'::json)
)
FROM pg_catalog.pg_control_system() ctl
WHERE NOT pg_catalog.pg_is_in_recovery()
  AND pg_catalog.has_schema_privilege(current_user,'plumego_role_ops','USAGE')
  AND pg_catalog.has_table_privilege(current_user,'plumego_role_ops.membership_receipts','SELECT')
  AND pg_catalog.has_table_privilege(current_user,'plumego_role_ops.membership_receipts','INSERT')
`

func postgresMembershipPlans(ctx context.Context, source postgresInventorySource) ([]OperationPlan, error) {
	if len(source.Memberships) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(source.Memberships)
	if err != nil {
		return nil, err
	}
	answer, err := runPostgresInventoryQuery(ctx, source, postgresMembershipCatalogSQL, "pairs="+string(raw))
	if err != nil {
		return nil, err
	}
	var result struct {
		SystemID string                    `json:"system_identifier"`
		States   []postgresMembershipState `json:"states"`
	}
	if err := decodePostgresInventoryQuery(answer, &result); err != nil || result.SystemID != source.SystemID ||
		result.States == nil || len(result.States) > len(source.Memberships) {
		return nil, errors.Join(errObservation, err)
	}
	var plans []OperationPlan
	for _, state := range result.States {
		if !slices.Contains(source.Memberships, state.postgresMembershipTarget) {
			return nil, errObservation
		}
		action := postgresMembershipGrant
		if state.Any {
			if !state.Own || !state.Managed {
				continue
			}
			action = postgresMembershipRevoke
		}
		binding, err := json.Marshal(state.postgresMembershipBinding)
		if err != nil {
			return nil, err
		}
		plans = append(plans, postgresMembershipPlan(source, state.postgresMembershipTarget, string(binding), action))
	}
	return plans, nil
}

const postgresMembershipEligibleSQL = `
    SELECT FROM states s CROSS JOIN pg_catalog.pg_control_system() ctl
    WHERE ctl.system_identifier::text=:'system_id' AND NOT pg_catalog.pg_is_in_recovery()
      AND (s.role_oid,s.member_oid,s.grantor_oid)=(:'role_oid'::bigint,:'member_oid'::bigint,:'grantor_oid'::bigint)
`

const postgresMembershipAfterSQL = postgresMembershipEligibleSQL + `
      AND CASE WHEN :'is_grant'::boolean THEN s.managed_edge ELSE NOT s.own_edge END
`

const postgresMutateMembershipSQL = postgresWriteTransactionSQL + `
SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended('plumego-membership:'||:'role_oid'||'/'||:'member_oid',0));
` + postgresMembershipStateQuery + `
SELECT EXISTS (` + postgresMembershipEligibleSQL + `
      AND CASE WHEN :'is_grant'::boolean THEN NOT s.any_edge ELSE s.managed_edge END
      AND NOT EXISTS (SELECT FROM plumego_role_ops.membership_receipts WHERE operation_key=:'operation_key')
) AS eligible \gset
\if :eligible
\if :is_grant
GRANT :"role" TO :"member" WITH ADMIN FALSE, INHERIT TRUE, SET FALSE GRANTED BY CURRENT_USER;
\else
REVOKE :"role" FROM :"member" GRANTED BY CURRENT_USER RESTRICT;
\endif
` + postgresMembershipStateQuery + `
SELECT EXISTS (` + postgresMembershipAfterSQL + `) AS verified \gset
\if :verified
INSERT INTO plumego_role_ops.membership_receipts(operation_key) VALUES (:'operation_key');
COMMIT;
SELECT 'committed';
\else
ROLLBACK;
SELECT 'not_sent';
\endif
\else
ROLLBACK;
SELECT 'not_sent';
\endif
`

const postgresMembershipReadbackSQL = postgresMembershipStateQuery + `
SELECT pg_catalog.json_build_object('verified', EXISTS (` + postgresMembershipAfterSQL + `
    AND EXISTS (SELECT FROM plumego_role_ops.membership_receipts WHERE operation_key=:'operation_key')
))
`

func runPostgresMembershipOperation(ctx context.Context, cfg collectorConfig, journalScope string, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	binding, valid := op.Plan.postgresMembershipBinding()
	if !valid {
		return "", false, operationError("plan", ErrConflict)
	}
	target := postgresMembershipTarget{Role: op.Plan.Resource, Member: op.Plan.Source}
	for _, source := range cfg.PostgresInventorySources {
		if source.Name == op.Plan.Target && source.generation() == op.Plan.Generation && slices.Contains(source.Memberships, target) {
			return executePostgresMembership(ctx, source, target, binding, journalScope, op, execute, authorize)
		}
	}
	return "", false, operationError("profile", ErrMissing)
}

func executePostgresMembership(ctx context.Context, source postgresInventorySource, target postgresMembershipTarget,
	binding postgresMembershipBinding, scope string, op Operation, execute bool, authorize operationGate,
) (string, bool, error) {
	raw, err := json.Marshal([]postgresMembershipTarget{target})
	if err != nil {
		return "", false, err
	}
	grant := op.Plan.Action == postgresMembershipGrant
	variables := []string{"pairs=" + string(raw), "role=" + target.Role, "member=" + target.Member, "system_id=" + source.SystemID,
		"role_oid=" + strconv.FormatUint(uint64(binding.RoleOID), 10), "member_oid=" + strconv.FormatUint(uint64(binding.MemberOID), 10),
		"grantor_oid=" + strconv.FormatUint(uint64(binding.GrantorOID), 10), "is_grant=" + strconv.FormatBool(grant),
		"operation_key=" + digest([]byte(strings.Join([]string{scope, op.ID, op.Plan.SHA256}, "\x00")))}
	if execute {
		plans, err := postgresMembershipPlans(ctx, source)
		if err != nil || !slices.Contains(plans, op.Plan) {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		if authorize == nil {
			return "", false, operationError("authorization", ErrConflict)
		}
		if err := authorize(ctx); err != nil {
			return "", false, operationError("authorization", err)
		}
		answer, err := runPostgresMutation(ctx, source, postgresMutateMembershipSQL, variables...)
		if err == nil && strings.TrimSpace(string(answer)) == "not_sent" {
			return "", false, operationError("database_precondition", ErrConflict)
		}
		if err != nil || strings.TrimSpace(string(answer)) != "committed" {
			return "", true, operationError("database_write", errors.Join(ErrConflict, err))
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	answer, err := runPostgresInventoryQuery(ctx, source, postgresMembershipReadbackSQL, variables...)
	var readback struct {
		Verified bool `json:"verified"`
	}
	if err == nil {
		err = decodePostgresInventoryQuery(answer, &readback)
	}
	if err != nil || !readback.Verified {
		return "", execute, operationError("readback", errors.Join(ErrConflict, err))
	}
	state := "membership_revoked"
	if grant {
		state = "membership_granted"
	}
	return state, execute, nil
}
