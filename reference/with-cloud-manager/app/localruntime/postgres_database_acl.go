package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

const postgresDatabaseACLKind = "site-postgres-database-acl"
const postgresDatabaseACLGrant = "grant-database-privilege"
const postgresDatabaseACLRevoke = "revoke-database-privilege"

type postgresDatabaseACLTarget struct {
	Database  string `json:"database"`
	Role      string `json:"role"`
	Privilege string `json:"privilege"`
}

func (target postgresDatabaseACLTarget) valid() bool {
	return target.Database != "" && validPostgresCatalogText(target.Database) && len(target.Database) <= 63 &&
		validPostgresManagedRole(target.Role) &&
		(target.Privilege == "CONNECT" || target.Privilege == "CREATE" || target.Privilege == "TEMPORARY")
}

func validPostgresDatabaseACLTargets(targets []postgresDatabaseACLTarget) bool {
	if len(targets) > maxPostgresRoles {
		return false
	}
	seen := make(map[postgresDatabaseACLTarget]bool, len(targets))
	for _, target := range targets {
		if !target.valid() || seen[target] {
			return false
		}
		seen[target] = true
	}
	return true
}

type postgresDatabaseACLBinding struct {
	Privilege   string `json:"privilege"`
	DatabaseOID uint32 `json:"database_oid"`
	OwnerOID    uint32 `json:"owner_oid"`
	RoleOID     uint32 `json:"role_oid"`
	GrantorOID  uint32 `json:"grantor_oid"`
}

func (p OperationPlan) postgresDatabaseACLBinding() (postgresDatabaseACLBinding, bool) {
	var binding postgresDatabaseACLBinding
	if p.Kind != postgresDatabaseACLKind || (p.Action != postgresDatabaseACLGrant && p.Action != postgresDatabaseACLRevoke) ||
		!protectionScheduleName.MatchString(p.Target) || !validSHA(p.Generation) || p.ArtifactSHA256 != p.Generation ||
		p.Origin != "" || p.Version != "" || p.Size != 0 || p.BaselineSHA256 != "" ||
		p.SHA256 != p.postgresAccessFingerprint() || json.Unmarshal([]byte(p.Manifest), &binding) != nil ||
		binding.DatabaseOID == 0 || binding.OwnerOID == 0 || binding.RoleOID == 0 || binding.GrantorOID == 0 ||
		binding.OwnerOID == binding.RoleOID || binding.OwnerOID == binding.GrantorOID || binding.RoleOID == binding.GrantorOID ||
		!(postgresDatabaseACLTarget{p.Resource, p.Source, binding.Privilege}).valid() {
		return binding, false
	}
	raw, err := json.Marshal(binding)
	return binding, err == nil && string(raw) == p.Manifest
}

type postgresDatabaseACLState struct {
	Database string `json:"database"`
	Role     string `json:"role"`
	postgresDatabaseACLBinding
	Own      bool `json:"own_edge"`
	CanGrant bool `json:"own_grant_option"`
}

func postgresDatabaseACLPlans(ctx context.Context, source postgresInventorySource) ([]OperationPlan, error) {
	if len(source.DatabaseACL) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(source.DatabaseACL)
	if err != nil {
		return nil, err
	}
	answer, err := runPostgresInventoryQuery(ctx, source, postgresDatabaseACLCatalogSQL, "targets="+string(raw))
	if err != nil {
		return nil, err
	}
	var catalog struct {
		SystemID string                     `json:"system_identifier"`
		States   []postgresDatabaseACLState `json:"states"`
	}
	if err := decodePostgresInventoryQuery(answer, &catalog); err != nil || catalog.SystemID != source.SystemID ||
		catalog.States == nil || len(catalog.States) > len(source.DatabaseACL) {
		return nil, errors.Join(errObservation, err)
	}
	var plans []OperationPlan
	for _, state := range catalog.States {
		if !slices.Contains(source.DatabaseACL, postgresDatabaseACLTarget{state.Database, state.Role, state.Privilege}) {
			return nil, errObservation
		}
		if state.CanGrant {
			continue
		}
		binding, err := json.Marshal(state.postgresDatabaseACLBinding)
		if err != nil {
			return nil, err
		}
		action := postgresDatabaseACLGrant
		if state.Own {
			action = postgresDatabaseACLRevoke
		}
		plan := OperationPlan{Kind: postgresDatabaseACLKind, Target: source.Name, Action: action, Resource: state.Database,
			Source: state.Role, Generation: source.generation(), Manifest: string(binding), ArtifactSHA256: source.generation()}
		plan.SHA256 = plan.postgresAccessFingerprint()
		if _, valid := plan.postgresDatabaseACLBinding(); !valid {
			return nil, errObservation
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func runPostgresDatabaseACLOperation(ctx context.Context, cfg collectorConfig, scope string, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	binding, valid := op.Plan.postgresDatabaseACLBinding()
	if !valid {
		return "", false, operationError("plan", ErrConflict)
	}
	target := postgresDatabaseACLTarget{op.Plan.Resource, op.Plan.Source, binding.Privilege}
	for _, source := range cfg.PostgresInventorySources {
		if source.Name == op.Plan.Target && source.generation() == op.Plan.Generation && slices.Contains(source.DatabaseACL, target) {
			return executePostgresDatabaseACL(ctx, source, target, binding, scope, op, execute, authorize)
		}
	}
	return "", false, operationError("profile", ErrMissing)
}

func executePostgresDatabaseACL(ctx context.Context, source postgresInventorySource, target postgresDatabaseACLTarget,
	binding postgresDatabaseACLBinding, scope string, op Operation, execute bool, authorize operationGate,
) (string, bool, error) {
	raw, err := json.Marshal([]postgresDatabaseACLTarget{target})
	if err != nil {
		return "", false, err
	}
	grant := op.Plan.Action == postgresDatabaseACLGrant
	variables := []string{"targets=" + string(raw), "database=" + target.Database, "role=" + target.Role,
		"privilege=" + binding.Privilege, "system_id=" + source.SystemID, "is_grant=" + strconv.FormatBool(grant),
		"database_oid=" + strconv.FormatUint(uint64(binding.DatabaseOID), 10), "owner_oid=" + strconv.FormatUint(uint64(binding.OwnerOID), 10),
		"role_oid=" + strconv.FormatUint(uint64(binding.RoleOID), 10), "grantor_oid=" + strconv.FormatUint(uint64(binding.GrantorOID), 10),
		"operation_key=" + digest([]byte(strings.Join([]string{scope, op.ID, op.Plan.SHA256}, "\x00")))}
	if execute {
		plans, err := postgresDatabaseACLPlans(ctx, source)
		if err != nil || !slices.Contains(plans, op.Plan) || authorize == nil {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		if err := authorize(ctx); err != nil {
			return "", false, operationError("authorization", err)
		}
		answer, err := runPostgresMutation(ctx, source, postgresMutateDatabaseACLSQL, variables...)
		if err == nil && strings.TrimSpace(string(answer)) == "not_sent" {
			return "", false, operationError("database_precondition", ErrConflict)
		}
		if err != nil || strings.TrimSpace(string(answer)) != "committed" {
			return "", true, operationError("database_write", errors.Join(ErrConflict, err))
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	answer, err := runPostgresInventoryQuery(ctx, source, postgresDatabaseACLReadbackSQL, variables...)
	var result struct {
		Verified bool `json:"verified"`
	}
	if err == nil {
		err = decodePostgresInventoryQuery(answer, &result)
	}
	if err != nil || !result.Verified {
		return "", execute, operationError("readback", errors.Join(ErrConflict, err))
	}
	if grant {
		return "database_privilege_granted", execute, nil
	}
	return "database_privilege_revoked", execute, nil
}
