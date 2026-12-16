package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	mysqlDatabaseACLKind   = "site-mysql-database-acl"
	mysqlDatabaseACLGrant  = "grant-database-privilege"
	mysqlDatabaseACLRevoke = "revoke-database-privilege"
	maxMySQLACLTargets     = 8
)

var (
	mysqlACLUser = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	mysqlACLHost = regexp.MustCompile(`^[a-z0-9%.:_-]{1,255}$`)
)

type mysqlACLTarget struct {
	Database  string `json:"database"`
	User      string `json:"user"`
	Host      string `json:"host"`
	Privilege string `json:"privilege"`
	Kind      string `json:"object_kind,omitempty"`
	Object    string `json:"object,omitempty"`
	Column    string `json:"column,omitempty"`
}

type mysqlACLBinding struct {
	mysqlACLTarget
	Before uint32 `json:"before"`
}

func (target mysqlACLTarget) valid() bool {
	if !validManagedMySQLDatabase(target.Database) || !mysqlACLUser.MatchString(target.User) ||
		target.User == "root" || !mysqlACLHost.MatchString(target.Host) {
		return false
	}
	if target.Kind == "" {
		return target.Object == "" && target.Column == "" &&
			slices.Contains([]string{"SELECT", "INSERT", "UPDATE", "DELETE"}, target.Privilege)
	}
	if !validMySQLObjectName(target.Object) ||
		(target.Kind == "column" && !validMySQLObjectName(target.Column)) ||
		(target.Kind != "column" && target.Column != "") {
		return false
	}
	return target.Privilege != "GRANT" && target.privilegeBit() != 0
}

var mysqlObjectPrivilegeOrder = map[string][]string{
	"table": {"SELECT", "INSERT", "UPDATE", "DELETE", "CREATE", "DROP", "GRANT",
		"REFERENCES", "INDEX", "ALTER", "CREATE VIEW", "SHOW VIEW", "TRIGGER"},
	"column":    {"SELECT", "INSERT", "UPDATE", "REFERENCES"},
	"function":  {"EXECUTE", "ALTER ROUTINE", "GRANT"},
	"procedure": {"EXECUTE", "ALTER ROUTINE", "GRANT"},
}

func (target mysqlACLTarget) privilegeBit() uint32 {
	if target.Kind != "" {
		if index := slices.Index(mysqlObjectPrivilegeOrder[target.Kind], target.Privilege); index >= 0 {
			return 1 << index
		}
		return 0
	}
	for i, privilege := range mysqlSchemaPrivilegeColumns {
		if privilege.name == target.Privilege {
			return 1 << i
		}
	}
	return 0
}

func (binding mysqlACLBinding) validMask() bool {
	if binding.Kind == "" {
		return binding.Before < 1<<len(mysqlSchemaPrivilegeColumns)
	}
	privileges := mysqlObjectPrivilegeOrder[binding.Kind]
	grantIndex := slices.Index(privileges, "GRANT")
	return binding.Before < 1<<len(privileges) && (grantIndex < 0 || binding.Before&(1<<grantIndex) == 0)
}

func (source mysqlInventorySource) validACLPolicy() bool {
	if len(source.ACLTargets) == 0 {
		return source.ACLOptions == ""
	}
	if len(source.ACLTargets) > maxMySQLACLTargets || !cleanAbsolute(source.ACLOptions) ||
		source.ACLOptions == source.DefaultsFile || source.ACLOptions == source.GrantOptions || source.ACLOptions == source.WriterOptions {
		return false
	}
	for i, target := range source.ACLTargets {
		if !target.valid() || slices.Contains(source.ACLTargets[:i], target) {
			return false
		}
	}
	return true
}

func mysqlACLPlan(instance, generation string, binding mysqlACLBinding) (OperationPlan, error) {
	body, err := json.Marshal(binding)
	if err != nil {
		return OperationPlan{}, err
	}
	action := mysqlDatabaseACLGrant
	if binding.Before&binding.privilegeBit() != 0 {
		action = mysqlDatabaseACLRevoke
	}
	plan := OperationPlan{Kind: mysqlDatabaseACLKind, Action: action,
		Target: instance, Resource: binding.Database, Source: binding.User + "@" + binding.Host,
		Generation: generation, ArtifactSHA256: generation, Manifest: string(body)}
	plan.SHA256 = digest([]byte(strings.Join([]string{plan.Kind, action, instance, generation, plan.Manifest}, "\x00")))
	return plan, nil
}

func (p OperationPlan) mysqlACLBinding() (mysqlACLBinding, bool) {
	var binding mysqlACLBinding
	if !protectionScheduleName.MatchString(p.Target) || !validSHA(p.Generation) ||
		len(p.Manifest) > 1536 || json.Unmarshal([]byte(p.Manifest), &binding) != nil || !binding.valid() ||
		!binding.validMask() {
		return binding, false
	}
	expected, err := mysqlACLPlan(p.Target, p.Generation, binding)
	return binding, err == nil && p == expected
}

func mysqlACLPlans(ctx context.Context, source mysqlInventorySource) ([]OperationPlan, error) {
	if len(source.ACLTargets) == 0 {
		return nil, nil
	}
	input, err := json.Marshal(source.ACLTargets)
	if err != nil {
		return nil, err
	}
	raw, err := runMySQLCommand(ctx, source, source.ACLOptions, mysqlACLPlansSQL(hex.EncodeToString(input), source.ACLTargets))
	if err != nil {
		return nil, err
	}
	var observed struct {
		UUID     string            `json:"server_uuid"`
		Bindings []mysqlACLBinding `json:"bindings"`
	}
	if err := json.Unmarshal(raw, &observed); err != nil || observed.UUID != source.ServerUUID ||
		observed.Bindings == nil || len(observed.Bindings) > len(source.ACLTargets) {
		return nil, errors.Join(errObservation, err)
	}
	plans := make([]OperationPlan, 0, len(observed.Bindings))
	for _, binding := range observed.Bindings {
		if !slices.Contains(source.ACLTargets, binding.mysqlACLTarget) {
			return nil, errObservation
		}
		plan, err := mysqlACLPlan(source.Name, source.generation(), binding)
		if err != nil {
			return nil, err
		}
		if _, valid := plan.mysqlACLBinding(); !valid {
			return nil, errObservation
		}
		plans = append(plans, plan)
	}
	slices.SortFunc(plans, func(a, b OperationPlan) int { return strings.Compare(a.SHA256, b.SHA256) })
	return plans, nil
}

func runMySQLDatabaseACL(ctx context.Context, cfg collectorConfig, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	binding, valid := op.Plan.mysqlACLBinding()
	if !valid {
		return "", false, operationError("plan", ErrConflict)
	}
	for _, source := range cfg.MySQLInventorySources {
		if source.Name == op.Plan.Target && source.generation() == op.Plan.Generation &&
			slices.Contains(source.ACLTargets, binding.mysqlACLTarget) {
			return applyMySQLDatabaseACL(ctx, source, binding, op, execute, authorize)
		}
	}
	return "", false, operationError("profile", ErrMissing)
}

func applyMySQLDatabaseACL(ctx context.Context, source mysqlInventorySource, binding mysqlACLBinding,
	op Operation, execute bool, authorize operationGate,
) (string, bool, error) {
	if execute {
		plans, err := mysqlACLPlans(ctx, source)
		if err != nil || !slices.Contains(plans, op.Plan) {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		if authorize == nil {
			return "", false, operationError("authorization", ErrConflict)
		}
		if err := authorize(ctx); err != nil {
			return "", false, operationError("authorization", err)
		}
		raw, err := runMySQLCommand(ctx, source, source.ACLOptions, mysqlACLMutationSQL(source, binding, op.Plan.Action))
		switch {
		case err == nil && strings.TrimSpace(string(raw)) == "not_sent":
			return "", false, operationError("database_precondition", ErrConflict)
		case err != nil || strings.TrimSpace(string(raw)) != "committed":
			return "", true, operationError("database_write", errors.Join(ErrConflict, err))
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	after := binding.Before ^ binding.privilegeBit()
	raw, err := runMySQLCommand(ctx, source, source.ACLOptions, sqlMySQLACLState(source, binding, after))
	if err != nil || strings.TrimSpace(string(raw)) != "1" {
		return "", execute, operationError("readback", errors.Join(ErrConflict, err))
	}
	if op.Plan.Action == mysqlDatabaseACLGrant {
		return "database_privilege_granted", execute, nil
	}
	return "database_privilege_revoked", execute, nil
}

func sqlMySQLACLState(source mysqlInventorySource, binding mysqlACLBinding, expected uint32) string {
	return fmt.Sprintf("SELECT BINARY @@GLOBAL.server_uuid='%s' AND EXISTS (%s)",
		source.ServerUUID, mysqlACLMatchSQL(binding.mysqlACLTarget, expected))
}
