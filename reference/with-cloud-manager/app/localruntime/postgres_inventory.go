package localruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const postgresInventoryKind = "postgres-instance"
const maxPostgresInventorySources = 4
const maxPostgresDatabases = 64

type postgresInventorySource struct {
	DatabaseACL    []postgresDatabaseACLTarget `json:"database_acl,omitempty"`
	Memberships    []postgresMembershipTarget  `json:"role_memberships,omitempty"`
	CreatableRoles []string                    `json:"creatable_roles,omitempty"`
	Name           string                      `json:"name"`
	PSQL           string                      `json:"psql"`
	Socket         string                      `json:"socket_directory"`
	Port           int                         `json:"port,omitempty"`
	SystemID       string                      `json:"system_identifier"`
}

type PostgresInventory struct {
	DatabaseACLPlans []OperationPlan            `json:"database_acl_plans,omitempty"`
	MembershipPlans  []OperationPlan            `json:"membership_plans,omitempty"`
	RolePlans        []OperationPlan            `json:"role_plans,omitempty"`
	AccessDetails    bool                       `json:"access_details,omitempty"`
	AccessCatalog    bool                       `json:"access_catalog,omitempty"`
	Status           string                     `json:"status"`
	Generation       string                     `json:"generation,omitempty"`
	CheckedAt        time.Time                  `json:"checked_at"`
	Instance         *PostgresInstanceInventory `json:"instance,omitempty"`
}

type PostgresInstanceInventory struct {
	Version       int                `json:"version_number"`
	Standby       bool               `json:"standby"`
	DatabaseCount int                `json:"database_count"`
	Databases     []PostgresDatabase `json:"databases"`
}

type PostgresDatabase struct {
	OID                uint32 `json:"oid"`
	Name               string `json:"name"`
	Owner              string `json:"owner"`
	AcceptsConnections bool   `json:"accepts_connections"`
	ConnectionLimit    int    `json:"connection_limit"`
	Connections        int    `json:"connections"`
}

type postgresInventoryResult struct {
	SystemID string `json:"system_identifier"`
	PostgresInstanceInventory
}

var postgresSocketPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

var postgresInventoryStatement = fmt.Sprintf(`
WITH sample AS (
    SELECT d.oid::bigint AS oid, d.datname::text AS name, pg_catalog.pg_get_userbyid(d.datdba) AS owner,
           d.datallowconn AS accepts_connections, d.datconnlimit AS connection_limit,
           pg_catalog.pg_stat_get_db_numbackends(d.oid) AS connections
    FROM pg_catalog.pg_database d WHERE NOT d.datistemplate
    ORDER BY d.datname COLLATE "C" LIMIT %d
)
SELECT pg_catalog.json_build_object(
    'system_identifier', ctl.system_identifier::text,
    'version_number', pg_catalog.current_setting('server_version_num')::int,
    'standby', pg_catalog.pg_is_in_recovery(),
    'database_count', (SELECT count(*) FROM pg_catalog.pg_database WHERE NOT datistemplate),
    'databases', COALESCE((SELECT pg_catalog.json_agg(sample ORDER BY name COLLATE "C") FROM sample), '[]'::json)
)
FROM pg_catalog.pg_control_system() ctl
`, maxPostgresDatabases)

func validPostgresInventorySources(sources []postgresInventorySource) bool {
	if len(sources) > maxPostgresInventorySources {
		return false
	}
	names := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		_, duplicate := names[source.Name]
		id, err := strconv.ParseUint(source.SystemID, 10, 64)
		if duplicate || !validPostgresManagedRoles(source.CreatableRoles) || !validPostgresMembershipTargets(source.Memberships) || !validPostgresDatabaseACLTargets(source.DatabaseACL) || !protectionScheduleName.MatchString(source.Name) || !cleanAbsolute(source.PSQL) ||
			!cleanAbsolute(source.Socket) || !postgresSocketPath.MatchString(source.Socket) ||
			source.Port < 0 || source.Port > 65535 || err != nil || id == 0 || strconv.FormatUint(id, 10) != source.SystemID {
			return false
		}
		names[source.Name] = struct{}{}
	}
	return true
}

func collectPostgresInventory(ctx context.Context, sources []postgresInventorySource) ([]Resource, error) {
	items := make([]Resource, len(sources))
	failures := make([]error, len(sources))
	var group sync.WaitGroup
	for i, source := range sources {
		group.Go(func() {
			instance, err := readPostgresInventory(ctx, source)
			o := &PostgresInventory{Status: "observed", AccessCatalog: true, AccessDetails: true, Generation: source.generation(), CheckedAt: time.Now().UTC(), Instance: instance}
			state := "running"
			if err != nil {
				o.Status, state = "unavailable", "unknown"
				failures[i] = err
			}
			if err == nil && len(source.CreatableRoles) != 0 {
				o.RolePlans, failures[i] = postgresCreatableRoles(ctx, source)
			}
			if err == nil && len(source.Memberships) != 0 {
				var membershipErr error
				if instance.Version >= 160000 && !instance.Standby {
					o.MembershipPlans, membershipErr = postgresMembershipPlans(ctx, source)
				} else {
					membershipErr = errObservation
				}
				failures[i] = errors.Join(failures[i], membershipErr)
			}
			if err == nil && len(source.DatabaseACL) != 0 {
				var aclErr error
				if instance.Version >= 160000 && !instance.Standby {
					o.DatabaseACLPlans, aclErr = postgresDatabaseACLPlans(ctx, source)
				} else {
					aclErr = errObservation
				}
				failures[i] = errors.Join(failures[i], aclErr)
			}
			items[i] = Resource{ID: postgresInventoryKind + "/" + source.Name, Kind: postgresInventoryKind,
				Name: source.Name, State: state, PostgresInventory: o}
		})
	}
	group.Wait()
	return items, errors.Join(failures...)
}

func (source postgresInventorySource) generation() string {
	parts := []string{source.Name, source.PSQL, source.Socket, strconv.Itoa(source.Port), source.SystemID}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

func runPostgresInventoryQuery(ctx context.Context, source postgresInventorySource, statement string, variables ...string) ([]byte, error) {
	return runPostgresQuery(ctx, source, "postgres", statement, false, variables...)
}

func runPostgresMutation(ctx context.Context, source postgresInventorySource, statement string, variables ...string) ([]byte, error) {
	return runPostgresQuery(ctx, source, "postgres", statement, true, variables...)
}

var postgresConninfoValue = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

func runPostgresQuery(ctx context.Context, source postgresInventorySource, database, statement string, mutation bool, variables ...string) ([]byte, error) {
	port := source.Port
	if port == 0 {
		port = 5432
	}
	probe, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	args := []string{"--no-psqlrc", "--no-password", "--quiet", "--tuples-only", "--no-align",
		"--set=ON_ERROR_STOP=1", "--host", source.Socket, "--port", strconv.Itoa(port), "--dbname", "dbname='" + postgresConninfoValue.Replace(database) + "'"}
	for _, variable := range variables {
		args = append(args, "--set", variable)
	}
	cmd := exec.CommandContext(probe, source.PSQL, args...)
	cmd.Stdin = strings.NewReader(statement + "\n;\n")
	options := "PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=5000 -c search_path=pg_catalog"
	if mutation {
		options += " -c client_min_messages=warning"
	}
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C", "PGCLIENTENCODING=UTF8",
		"PGPASSFILE=/dev/null/.pgpass", options}
	cmd.WaitDelay = time.Second
	output := limitedOutput{left: 128 << 10}
	cmd.Stdout = &output
	var diagnostics postgresDiagnostic
	if mutation {
		cmd.Stderr = &diagnostics
	}
	if err := cmd.Run(); err != nil {
		return nil, errors.Join(fmt.Errorf("%w: PostgreSQL inventory probe failed", errObservation), probe.Err())
	}
	if diagnostics {
		return nil, fmt.Errorf("%w: PostgreSQL emitted a diagnostic during mutation", errObservation)
	}

	return output.Bytes(), nil
}

type postgresDiagnostic bool

func (seen *postgresDiagnostic) Write(data []byte) (int, error) {
	if len(data) != 0 {
		*seen = true
	}
	return len(data), nil
}

func decodePostgresInventoryQuery(raw []byte, result any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(result); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errObservation
	}
	return nil
}

func readPostgresInventory(ctx context.Context, source postgresInventorySource) (*PostgresInstanceInventory, error) {
	output, err := runPostgresInventoryQuery(ctx, source, postgresInventoryStatement)
	if err != nil {
		return nil, err
	}
	var result postgresInventoryResult
	if err := decodePostgresInventoryQuery(output, &result); err != nil || !result.PostgresInstanceInventory.valid() {
		return nil, fmt.Errorf("%w: invalid PostgreSQL inventory", errObservation)
	}
	if result.SystemID != source.SystemID {
		return nil, fmt.Errorf("%w: PostgreSQL instance identity mismatch", errObservation)
	}
	return &result.PostgresInstanceInventory, nil
}

func (instance PostgresInstanceInventory) valid() bool {
	if instance.Version < 100000 || instance.Version > 999999 || instance.Databases == nil ||
		instance.DatabaseCount < 0 || uint64(instance.DatabaseCount) > 4_294_967_295 || len(instance.Databases) != min(maxPostgresDatabases, instance.DatabaseCount) {
		return false
	}
	return validPostgresDatabaseRows(instance.Databases, "")
}

func validPostgresDatabaseRows(rows []PostgresDatabase, after string) bool {
	ids := make(map[uint32]struct{}, len(rows))
	lastName := after
	for _, db := range rows {
		_, duplicate := ids[db.OID]
		if duplicate || db.OID == 0 || db.Name <= lastName || !utf8.ValidString(db.Name) || len(db.Name) > 256 ||
			db.Owner == "" || !utf8.ValidString(db.Owner) || len(db.Owner) > 256 ||
			db.ConnectionLimit < -2 || db.ConnectionLimit > 2147483647 || db.Connections < 0 || db.Connections > 2147483647 {
			return false
		}
		ids[db.OID] = struct{}{}
		lastName = db.Name
	}
	return true
}

func validPostgresInventoryResource(item Resource) bool {
	o := item.PostgresInventory
	if o == nil || o.CheckedAt.IsZero() || (o.AccessCatalog || o.Generation != "") && !validSHA(o.Generation) || o.AccessDetails && !o.AccessCatalog || !protectionScheduleName.MatchString(item.Name) ||
		item.ID != postgresInventoryKind+"/"+item.Name || item.Parent != "" || item.Runtime != "" ||
		item.Utilization != nil || item.CPU != 0 || item.CPUMilli != 0 || item.MemoryBytes != 0 || item.DiskBytes != 0 {
		return false
	}
	if len(o.RolePlans) > maxPostgresRoles || len(o.RolePlans) != 0 && o.Status != "observed" {
		return false
	}
	previous := ""
	for _, plan := range o.RolePlans {
		if !plan.validPostgresRole() || plan.Target != item.Name || plan.Generation != o.Generation || plan.Resource <= previous {
			return false
		}
		previous = plan.Resource
	}
	if len(o.MembershipPlans) > maxPostgresRoles || len(o.MembershipPlans) != 0 && o.Status != "observed" {
		return false
	}
	previous = ""
	for _, plan := range o.MembershipPlans {
		key := plan.Resource + "\x00" + plan.Source
		if _, valid := plan.postgresMembershipBinding(); !valid || plan.Target != item.Name ||
			plan.Generation != o.Generation || key <= previous {
			return false
		}
		previous = key
	}
	if len(o.DatabaseACLPlans) > maxPostgresRoles || len(o.DatabaseACLPlans) != 0 && o.Status != "observed" {
		return false
	}
	previous = ""
	for _, plan := range o.DatabaseACLPlans {
		binding, valid := plan.postgresDatabaseACLBinding()
		key := binding.target(plan.Resource, plan.Source).key()
		if !valid || plan.Target != item.Name || plan.Generation != o.Generation || key <= previous {
			return false
		}
		previous = key
	}
	if o.Status == "observed" {
		return item.State == "running" && o.Instance != nil && o.Instance.valid()
	}
	return o.Status == "unavailable" && item.State == "unknown" && o.Instance == nil
}
