package localruntime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const postgresDatabaseACLKind = "site-postgres-database-acl"
const postgresDatabaseACLGrant = "grant-database-privilege"
const postgresDatabaseACLRevoke = "revoke-database-privilege"

type postgresDatabaseACLTarget struct {
	Database  string `json:"database"`
	Role      string `json:"role"`
	Privilege string `json:"privilege"`
	postgresACLObject
}

type postgresACLObject struct {
	Kind   string `json:"object_kind,omitempty"`
	Schema string `json:"schema,omitempty"`
	Object string `json:"object,omitempty"`
}

func validPostgresACLName(name string) bool {
	return name != "" && len(name) <= 63 && validDatabaseCatalogText(name)
}

func (target postgresDatabaseACLTarget) valid() bool {
	if !validPostgresACLName(target.Database) || !validPostgresManagedRole(target.Role) {
		return false
	}
	if target.Kind == "" {
		return target.postgresACLObject == (postgresACLObject{}) &&
			(target.Privilege == "CONNECT" || target.Privilege == "CREATE" || target.Privilege == "TEMPORARY")
	}
	if !validPostgresACLName(target.Schema) || strings.HasPrefix(target.Schema, "pg_") || target.Schema == "information_schema" ||
		target.Schema == "plumego_database_ops" || target.Schema == "plumego_role_ops" {
		return false
	}
	switch target.Kind {
	case "schema":
		return target.Object == "" && (target.Privilege == "USAGE" || target.Privilege == "CREATE")
	case "table":
		return validPostgresACLName(target.Object) && slices.Contains([]string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE", "REFERENCES", "TRIGGER", "MAINTAIN"}, target.Privilege)
	case "sequence":
		return validPostgresACLName(target.Object) && (target.Privilege == "USAGE" || target.Privilege == "SELECT" || target.Privilege == "UPDATE")
	default:
		return false
	}
}

func (target postgresDatabaseACLTarget) key() string {
	return strings.Join([]string{target.Database, target.Role, target.Kind, target.Schema, target.Object, target.Privilege}, "\x00")
}

func (target postgresDatabaseACLTarget) connectionDatabase() string {
	if target.Kind == "" {
		return "postgres"
	}
	return target.Database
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
	postgresACLObject
	SchemaOID uint32 `json:"schema_oid,omitempty"`
	ObjectOID uint32 `json:"object_oid,omitempty"`
}

func (binding postgresDatabaseACLBinding) target(database, role string) postgresDatabaseACLTarget {
	return postgresDatabaseACLTarget{Database: database, Role: role, Privilege: binding.Privilege, postgresACLObject: binding.postgresACLObject}
}

func (p OperationPlan) postgresDatabaseACLBinding() (postgresDatabaseACLBinding, bool) {
	var binding postgresDatabaseACLBinding
	if p.Kind != postgresDatabaseACLKind || (p.Action != postgresDatabaseACLGrant && p.Action != postgresDatabaseACLRevoke) ||
		!protectionScheduleName.MatchString(p.Target) || !validSHA(p.Generation) || p.ArtifactSHA256 != p.Generation ||
		p.Origin != "" || p.Version != "" || p.Size != 0 || p.BaselineSHA256 != "" ||
		p.SHA256 != p.postgresAccessFingerprint() || json.Unmarshal([]byte(p.Manifest), &binding) != nil ||
		binding.DatabaseOID == 0 || binding.OwnerOID == 0 || binding.RoleOID == 0 || binding.GrantorOID == 0 ||
		binding.OwnerOID == binding.RoleOID || binding.OwnerOID == binding.GrantorOID || binding.RoleOID == binding.GrantorOID ||
		!binding.target(p.Resource, p.Source).valid() ||
		(binding.Kind == "" && (binding.SchemaOID != 0 || binding.ObjectOID != 0)) ||
		(binding.Kind == "schema" && (binding.SchemaOID == 0 || binding.ObjectOID != binding.SchemaOID)) ||
		((binding.Kind == "table" || binding.Kind == "sequence") && (binding.SchemaOID == 0 || binding.ObjectOID == 0)) {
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
	groups := make(map[string][]postgresDatabaseACLTarget)
	for _, target := range source.DatabaseACL {
		database := target.connectionDatabase()
		groups[database] = append(groups[database], target)
	}
	type result struct {
		plans []OperationPlan
		err   error
	}
	results := make(chan result, len(groups))
	var group sync.WaitGroup
	for database, targets := range groups {
		group.Go(func() {
			plans, err := queryPostgresDatabaseACLPlans(ctx, source, database, targets)
			results <- result{plans, err}
		})
	}
	group.Wait()
	close(results)
	var plans []OperationPlan
	var failures error
	for result := range results {
		plans = append(plans, result.plans...)
		failures = errors.Join(failures, result.err)
	}
	slices.SortFunc(plans, func(left, right OperationPlan) int {
		a, _ := left.postgresDatabaseACLBinding()
		b, _ := right.postgresDatabaseACLBinding()
		return cmp.Compare(a.target(left.Resource, left.Source).key(), b.target(right.Resource, right.Source).key())
	})
	return plans, failures
}

func queryPostgresDatabaseACLPlans(ctx context.Context, source postgresInventorySource, database string, targets []postgresDatabaseACLTarget) ([]OperationPlan, error) {
	raw, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	answer, err := runPostgresQuery(ctx, source, database, postgresDatabaseACLCatalogSQL, false, "targets="+string(raw))
	if err != nil {
		return nil, err
	}
	var catalog struct {
		SystemID string                     `json:"system_identifier"`
		States   []postgresDatabaseACLState `json:"states"`
	}
	if err := decodePostgresInventoryQuery(answer, &catalog); err != nil || catalog.SystemID != source.SystemID ||
		catalog.States == nil || len(catalog.States) > len(targets) {
		return nil, errors.Join(errObservation, err)
	}
	var plans []OperationPlan
	for _, state := range catalog.States {
		if !slices.Contains(targets, state.target(state.Database, state.Role)) {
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
	target := binding.target(op.Plan.Resource, op.Plan.Source)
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
		"schema=" + target.Schema, "object=" + target.Object, "object_kind=" + target.Kind,
		"schema_oid=" + strconv.FormatUint(uint64(binding.SchemaOID), 10), "object_oid=" + strconv.FormatUint(uint64(binding.ObjectOID), 10),
		"privilege=" + binding.Privilege, "system_id=" + source.SystemID, "is_grant=" + strconv.FormatBool(grant),
		"database_oid=" + strconv.FormatUint(uint64(binding.DatabaseOID), 10), "owner_oid=" + strconv.FormatUint(uint64(binding.OwnerOID), 10),
		"role_oid=" + strconv.FormatUint(uint64(binding.RoleOID), 10), "grantor_oid=" + strconv.FormatUint(uint64(binding.GrantorOID), 10),
		"operation_key=" + digest([]byte(strings.Join([]string{scope, op.ID, op.Plan.SHA256}, "\x00")))}
	if execute {
		plans, err := queryPostgresDatabaseACLPlans(ctx, source, target.connectionDatabase(), []postgresDatabaseACLTarget{target})
		if err != nil || !slices.Contains(plans, op.Plan) || authorize == nil {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		if err := authorize(ctx); err != nil {
			return "", false, operationError("authorization", err)
		}
		answer, err := runPostgresQuery(ctx, source, target.connectionDatabase(), postgresMutateDatabaseACLSQL, true, variables...)
		if err == nil && strings.TrimSpace(string(answer)) == "not_sent" {
			return "", false, operationError("database_precondition", ErrConflict)
		}
		if err != nil || strings.TrimSpace(string(answer)) != "committed" {
			return "", true, operationError("database_write", errors.Join(ErrConflict, err))
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	answer, err := runPostgresQuery(ctx, source, target.connectionDatabase(), postgresDatabaseACLReadbackSQL, false, variables...)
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
