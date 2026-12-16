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
	mysqlDatabaseCreateKind = "site-mysql-database"
	mysqlDatabaseCreated    = "database_created"
	maxMySQLCreateTargets   = 8
)

var (
	mysqlManagedDatabase  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	mysqlManagedCollation = regexp.MustCompile(`^utf8mb4_[a-z0-9_]{1,56}$`)
)

type mysqlCreateTarget struct {
	Name      string `json:"name"`
	Collation string `json:"collation"`
}

func (t mysqlCreateTarget) valid() bool {
	return validManagedMySQLDatabase(t.Name) && mysqlManagedCollation.MatchString(t.Collation)
}

func validManagedMySQLDatabase(name string) bool {
	if !mysqlManagedDatabase.MatchString(name) {
		return false
	}
	switch name {
	case "mysql", "sys", "information_schema", "performance_schema", "ndbinfo", "plumego_privilege_inventory":
		return false
	default:
		return true
	}
}

func (source mysqlInventorySource) validCreatePolicy() bool {
	if len(source.CreateDatabases) == 0 {
		return source.WriterOptions == ""
	}
	if len(source.CreateDatabases) > maxMySQLCreateTargets || !cleanAbsolute(source.WriterOptions) || source.WriterOptions == source.DefaultsFile {
		return false
	}
	seen := make(map[string]bool, len(source.CreateDatabases))
	for _, target := range source.CreateDatabases {
		if !target.valid() || seen[target.Name] {
			return false
		}
		seen[target.Name] = true
	}
	return true
}

func mysqlDatabaseCreatePlan(instance, generation string, target mysqlCreateTarget) OperationPlan {
	plan := OperationPlan{Kind: mysqlDatabaseCreateKind, Target: instance, Action: "create-database",
		Resource: target.Name, Source: target.Collation, Generation: generation, ArtifactSHA256: generation}
	plan.SHA256 = digest([]byte(strings.Join([]string{plan.Kind, plan.Target, plan.Action, plan.Resource, plan.Source, plan.Generation}, "\x00")))
	return plan
}

func (p OperationPlan) validMySQLDatabaseCreate() bool {
	target := mysqlCreateTarget{Name: p.Resource, Collation: p.Source}
	return protectionScheduleName.MatchString(p.Target) && validSHA(p.Generation) && target.valid() &&
		p == mysqlDatabaseCreatePlan(p.Target, p.Generation, target)
}

const mysqlCreateAvailableSQL = `
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
	'server_uuid', @@GLOBAL.server_uuid,
	'eligible', COALESCE((SELECT JSON_ARRAYAGG(requested.name)
		FROM JSON_TABLE(CONVERT(UNHEX('%s') USING utf8mb4), '$[*]' COLUMNS (
			name VARCHAR(64) PATH '$.name', collation_name VARCHAR(64) PATH '$.collation'
		)) AS requested
		WHERE %s), JSON_ARRAY())
)`

const mysqlServerWritable = `@@GLOBAL.read_only=0 AND @@GLOBAL.super_read_only=0 AND @@GLOBAL.innodb_flush_log_at_trx_commit=1`

func mysqlDatabaseAvailable(name, collation string) string {
	return mysqlServerWritable + fmt.Sprintf(`
		AND NOT EXISTS (SELECT 1 FROM information_schema.SCHEMATA WHERE BINARY LOWER(SCHEMA_NAME)=BINARY %s)
		AND EXISTS (SELECT 1 FROM information_schema.COLLATIONS WHERE COLLATION_NAME=%s AND CHARACTER_SET_NAME='utf8mb4')
	`, name, collation)
}

func mysqlCreatePlans(ctx context.Context, source mysqlInventorySource) ([]OperationPlan, error) {
	if len(source.CreateDatabases) == 0 {
		return nil, nil
	}
	candidates, err := json.Marshal(source.CreateDatabases)
	if err != nil {
		return nil, err
	}
	statement := fmt.Sprintf(mysqlCreateAvailableSQL, hex.EncodeToString(candidates),
		mysqlDatabaseAvailable("requested.name", "requested.collation_name"))
	raw, err := runMySQLCommand(ctx, source, source.WriterOptions, statement)
	if err != nil {
		return nil, err
	}
	var observation struct {
		ServerUUID string   `json:"server_uuid"`
		Eligible   []string `json:"eligible"`
	}
	if err := json.Unmarshal(raw, &observation); err != nil || observation.ServerUUID != source.ServerUUID ||
		observation.Eligible == nil || len(observation.Eligible) > len(source.CreateDatabases) {
		return nil, errors.Join(errObservation, err)
	}
	var plans []OperationPlan
	for _, target := range source.CreateDatabases {
		if slices.Contains(observation.Eligible, target.Name) {
			plans = append(plans, mysqlDatabaseCreatePlan(source.Name, source.generation(), target))
		}
	}
	if len(plans) != len(observation.Eligible) {
		return nil, errObservation
	}
	slices.SortFunc(plans, func(a, b OperationPlan) int { return strings.Compare(a.Resource, b.Resource) })
	return plans, nil
}

func runMySQLDatabaseCreate(ctx context.Context, cfg collectorConfig, journalScope string, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	plan := op.Plan
	if !plan.validMySQLDatabaseCreate() {
		return "", false, operationError("plan", ErrConflict)
	}
	for _, source := range cfg.MySQLInventorySources {
		if source.Name == plan.Target && source.generation() == plan.Generation &&
			slices.Contains(source.CreateDatabases, mysqlCreateTarget{Name: plan.Resource, Collation: plan.Source}) {
			return createMySQLDatabase(ctx, source, journalScope, op, execute, authorize)
		}
	}
	return "", false, operationError("profile", ErrMissing)
}

func createMySQLDatabase(ctx context.Context, source mysqlInventorySource, scope string, op Operation,
	execute bool, authorize operationGate,
) (string, bool, error) {
	plan := op.Plan
	marker := "plumego-create:" + digest([]byte(strings.Join([]string{scope, op.ID, plan.SHA256}, "\x00")))
	if execute {
		plans, err := mysqlCreatePlans(ctx, source)
		if err != nil || !slices.Contains(plans, plan) {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		if authorize == nil {
			return "", false, operationError("authorization", ErrConflict)
		}
		if err := authorize(ctx); err != nil {
			return "", false, operationError("authorization", err)
		}
		raw, err := runMySQLCommand(ctx, source, source.WriterOptions, mysqlDatabaseCreateSQL(source, plan, marker))
		switch {
		case err == nil && strings.TrimSpace(string(raw)) == "not_sent":
			return "", false, operationError("database_precondition", ErrConflict)
		case err != nil || strings.TrimSpace(string(raw)) != "committed":
			return "", true, operationError("database_write", errors.Join(ErrConflict, err))
		}
	} else if op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	raw, err := runMySQLCommand(ctx, source, source.WriterOptions, mysqlDatabaseReadbackSQL(source, plan, marker))
	if err != nil || strings.TrimSpace(string(raw)) != "1" {
		return "", execute, operationError("readback", errors.Join(ErrConflict, err))
	}
	return mysqlDatabaseCreated, execute, nil
}
