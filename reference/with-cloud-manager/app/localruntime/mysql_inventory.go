package localruntime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	mysqlInventoryKind = "mysql-instance"
	maxMySQLInstances  = 4
	maxMySQLDatabases  = 64
)

var (
	mysqlServerUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	mysqlVersion    = regexp.MustCompile(`^8\.(0|4)\.[0-9]{1,3}(-[A-Za-z0-9.+~_-]{1,64})?$`)
	mysqlIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_]{1,64}$`)
)

type mysqlInventorySource struct {
	Name               string              `json:"name"`
	MySQL              string              `json:"mysql"`
	Socket             string              `json:"socket"`
	DefaultsFile       string              `json:"defaults_file"`
	ServerUUID         string              `json:"server_uuid"`
	WriterOptions      string              `json:"writer_defaults_file,omitempty"`
	CreateDatabases    []mysqlCreateTarget `json:"create_databases,omitempty"`
	GrantOptions       string              `json:"grant_defaults_file,omitempty"`
	GrantDatabases     []string            `json:"grant_databases,omitempty"`
	RoleAccounts       []string            `json:"role_accounts,omitempty"`
	ObjectGrantCatalog bool                `json:"object_grant_catalog,omitempty"`
	GlobalGrantCatalog bool                `json:"global_grant_catalog,omitempty"`
	ACLOptions         string              `json:"acl_defaults_file,omitempty"`
	ACLTargets         []mysqlACLTarget    `json:"acl_targets,omitempty"`
}

type MySQLInventory struct {
	ObjectGrantCatalog bool                    `json:"object_grant_catalog,omitempty"`
	Generation         string                  `json:"generation,omitempty"`
	Status             string                  `json:"status"`
	CheckedAt          time.Time               `json:"checked_at"`
	Instance           *MySQLInstanceInventory `json:"instance,omitempty"`
	CreatePlans        []OperationPlan         `json:"create_plans,omitempty"`
	ACLPlans           []OperationPlan         `json:"acl_plans,omitempty"`
	GrantDatabases     []string                `json:"grant_databases,omitempty"`
	RoleAccounts       []string                `json:"role_accounts,omitempty"`
}

type MySQLInstanceInventory struct {
	Version       string          `json:"version"`
	ReadOnly      bool            `json:"read_only"`
	SuperReadOnly bool            `json:"super_read_only"`
	DatabaseCount int             `json:"database_count"`
	Databases     []MySQLDatabase `json:"databases"`
}

type MySQLDatabase struct {
	Name      string `json:"name"`
	Charset   string `json:"charset"`
	Collation string `json:"collation"`
}

var mysqlInventorySQL = fmt.Sprintf(`
WITH visible_databases AS (
	SELECT SCHEMA_NAME, DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME
	FROM information_schema.SCHEMATA
	WHERE BINARY SCHEMA_NAME NOT IN ('mysql', 'information_schema', 'performance_schema', 'sys', 'plumego_privilege_inventory')
), sample AS (
	SELECT * FROM visible_databases ORDER BY BINARY SCHEMA_NAME LIMIT %d
)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
	'server_uuid', @@GLOBAL.server_uuid, 'version', @@GLOBAL.version,
	'read_only', IF(@@GLOBAL.read_only, CAST('true' AS JSON), CAST('false' AS JSON)),
	'super_read_only', IF(@@GLOBAL.super_read_only, CAST('true' AS JSON), CAST('false' AS JSON)),
	'database_count', (SELECT COUNT(*) FROM visible_databases),
	'databases', COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT(
		'name', SCHEMA_NAME, 'charset', DEFAULT_CHARACTER_SET_NAME,
		'collation', DEFAULT_COLLATION_NAME
	)) FROM sample), JSON_ARRAY())
)`, maxMySQLDatabases)

func validMySQLInventorySources(sources []mysqlInventorySource) bool {
	if len(sources) > maxMySQLInstances {
		return false
	}
	names := make(map[string]bool, len(sources))
	identities := make(map[string]bool, len(sources))
	for _, source := range sources {
		if names[source.Name] || identities[source.ServerUUID] || !protectionScheduleName.MatchString(source.Name) ||
			!cleanAbsolute(source.MySQL) || !cleanAbsolute(source.Socket) || !cleanAbsolute(source.DefaultsFile) ||
			!mysqlServerUUID.MatchString(source.ServerUUID) || !source.validCreatePolicy() || !source.validACLPolicy() || !validMySQLGrantDatabases(source.GrantDatabases) ||
			!validMySQLRoleAccounts(source.RoleAccounts) || len(source.RoleAccounts) > 0 && len(source.GrantDatabases) == 0 ||
			(source.GlobalGrantCatalog || source.ObjectGrantCatalog) && len(source.RoleAccounts) == 0 ||
			(len(source.GrantDatabases) > 0) != (source.GrantOptions != "") ||
			source.GrantOptions != "" && (!cleanAbsolute(source.GrantOptions) || source.GrantOptions == source.DefaultsFile ||
				source.GrantOptions == source.WriterOptions) {
			return false
		}
		names[source.Name] = true
		identities[source.ServerUUID] = true
	}
	return true
}

func (source mysqlInventorySource) generation() string {
	identity := strings.Join([]string{source.Name, source.MySQL, source.Socket, source.DefaultsFile, source.ServerUUID}, "\x00")
	if source.WriterOptions != "" {
		identity += "\x00" + source.WriterOptions
	}
	if source.GrantOptions != "" {
		identity += "\x00grants\x00" + source.GrantOptions
	}
	if source.ACLOptions != "" {
		identity += "\x00acl\x00" + source.ACLOptions
	}
	if source.ObjectGrantCatalog {
		identity += "\x00object-grants"
	}
	if source.GlobalGrantCatalog {
		identity += "\x00global-grants"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func runMySQLRead(ctx context.Context, source mysqlInventorySource, statement string) ([]byte, error) {
	return runMySQLCommand(ctx, source, source.DefaultsFile, statement)
}

func runMySQLCommand(ctx context.Context, source mysqlInventorySource, options, statement string) ([]byte, error) {
	if _, err := privateFile(options, 8<<10); err != nil {
		return nil, fmt.Errorf("%w: MySQL client options unavailable", errObservation)
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, source.MySQL, "--defaults-file="+options, "--no-login-paths",
		"--protocol=SOCKET", "--socket="+source.Socket, "--connect-timeout=3", "--local-infile=OFF",
		"--batch", "--skip-force", "--skip-reconnect", "--binary-mode", "--raw", "--skip-column-names", "--default-character-set=utf8mb4", "--execute", statement)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "TZ=UTC"}
	cmd.WaitDelay = time.Second
	out := limitedOutput{left: 128 << 10}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: MySQL client command failed", errObservation)
	}
	return out.Bytes(), nil
}

func readMySQLInventory(ctx context.Context, source mysqlInventorySource) (*MySQLInstanceInventory, error) {
	raw, err := runMySQLRead(ctx, source, mysqlInventorySQL)
	if err != nil {
		return nil, err
	}
	var result struct {
		ServerUUID string `json:"server_uuid"`
		MySQLInstanceInventory
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) || len(result.Databases) > maxMySQLDatabases {
		return nil, fmt.Errorf("%w: invalid MySQL inventory", errObservation)
	}
	if result.ServerUUID != source.ServerUUID {
		return nil, fmt.Errorf("%w: MySQL instance identity mismatch", errObservation)
	}
	slices.SortFunc(result.Databases, func(a, b MySQLDatabase) int { return strings.Compare(a.Name, b.Name) })
	if !result.MySQLInstanceInventory.valid() {
		return nil, fmt.Errorf("%w: invalid MySQL inventory", errObservation)
	}
	return &result.MySQLInstanceInventory, nil
}

func collectMySQLInventory(ctx context.Context, sources []mysqlInventorySource) ([]Resource, error) {
	items := make([]Resource, len(sources))
	failures := make([]error, len(sources))
	var group sync.WaitGroup
	for i, source := range sources {
		group.Go(func() {
			instance, err := readMySQLInventory(ctx, source)
			observation := &MySQLInventory{Status: "observed", Generation: source.generation(), CheckedAt: time.Now().UTC(), Instance: instance}
			state := "running"
			if err != nil {
				observation.Status, state = "unavailable", "unknown"
			} else {
				observation.GrantDatabases = source.GrantDatabases
				observation.RoleAccounts = source.RoleAccounts
				observation.ObjectGrantCatalog = source.ObjectGrantCatalog
				if !instance.ReadOnly {
					observation.CreatePlans, err = mysqlCreatePlans(ctx, source)
					var aclErr error
					observation.ACLPlans, aclErr = mysqlACLPlans(ctx, source)
					err = errors.Join(err, aclErr)
				}
			}
			if err != nil {
				failures[i] = fmt.Errorf("%s: %w", source.Name, err)
			}
			items[i] = Resource{ID: mysqlInventoryKind + "/" + source.Name, Kind: mysqlInventoryKind,
				Name: source.Name, State: state, MySQLInventory: observation}
		})
	}
	group.Wait()
	return items, errors.Join(failures...)
}

func (instance MySQLInstanceInventory) valid() bool {
	if !mysqlVersion.MatchString(instance.Version) || instance.SuperReadOnly && !instance.ReadOnly ||
		instance.Databases == nil || instance.DatabaseCount < 0 || instance.DatabaseCount > 1<<31-1 ||
		len(instance.Databases) != min(maxMySQLDatabases, instance.DatabaseCount) {
		return false
	}
	return validMySQLDatabaseRows(instance.Databases, "")
}

func validMySQLDatabaseRows(rows []MySQLDatabase, previous string) bool {
	for _, db := range rows {
		if db.Name <= previous || !utf8.ValidString(db.Name) || utf8.RuneCountInString(db.Name) > 64 ||
			strings.ContainsRune(db.Name, 0) || !mysqlIdentifier.MatchString(db.Charset) || !mysqlIdentifier.MatchString(db.Collation) {
			return false
		}
		previous = db.Name
	}
	return true
}

func validMySQLInventoryResource(item Resource) bool {
	observation := item.MySQLInventory
	if observation == nil || observation.CheckedAt.IsZero() || observation.Generation != "" && !validSHA(observation.Generation) || !protectionScheduleName.MatchString(item.Name) ||
		item.ID != mysqlInventoryKind+"/"+item.Name || item.Parent != "" || item.Runtime != "" ||
		item.Utilization != nil || item.CPU != 0 || item.CPUMilli != 0 || item.MemoryBytes != 0 || item.DiskBytes != 0 {
		return false
	}
	previous := ""
	if len(observation.ACLPlans) > maxMySQLACLTargets || len(observation.CreatePlans) > maxMySQLCreateTargets || !validMySQLGrantDatabases(observation.GrantDatabases) ||
		!validMySQLRoleAccounts(observation.RoleAccounts) || observation.ObjectGrantCatalog && len(observation.RoleAccounts) == 0 || len(observation.RoleAccounts) > 0 && len(observation.GrantDatabases) == 0 ||
		len(observation.GrantDatabases) != 0 && observation.Generation == "" {
		return false
	}
	for _, plan := range observation.CreatePlans {
		if !plan.validMySQLDatabaseCreate() || plan.Target != item.Name || plan.Generation != observation.Generation || plan.Resource <= previous {
			return false
		}
		previous = plan.Resource
	}
	previous = ""
	for _, plan := range observation.ACLPlans {
		if _, valid := plan.mysqlACLBinding(); !valid || plan.Target != item.Name || plan.Generation != observation.Generation ||
			plan.SHA256 <= previous {
			return false
		}
		previous = plan.SHA256
	}
	switch observation.Status {
	case "observed":
		return item.State == "running" && observation.Instance != nil && observation.Instance.valid() &&
			(!observation.Instance.ReadOnly || len(observation.CreatePlans) == 0 && len(observation.ACLPlans) == 0)
	case "unavailable":
		return item.State == "unknown" && observation.Instance == nil && len(observation.CreatePlans) == 0 && len(observation.ACLPlans) == 0 && len(observation.GrantDatabases) == 0 && len(observation.RoleAccounts) == 0
	default:
		return false
	}
}
