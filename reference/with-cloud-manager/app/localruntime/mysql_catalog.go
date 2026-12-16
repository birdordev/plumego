package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const mysqlDatabasesView = "mysql-databases"

const mysqlCatalogStatement = `
WITH sample AS (
	SELECT SCHEMA_NAME, DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME
	FROM information_schema.SCHEMATA
	WHERE BINARY SCHEMA_NAME NOT IN ('mysql', 'information_schema', 'performance_schema', 'sys', 'plumego_privilege_inventory')
	  AND BINARY SCHEMA_NAME > UNHEX('%s')
	  AND LOCATE(
		BINARY LOWER(CONVERT(UNHEX('%s') USING utf8mb4)),
		BINARY LOWER(CONVERT(SCHEMA_NAME USING utf8mb4))
	  ) > 0
	ORDER BY BINARY SCHEMA_NAME LIMIT %d
)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
	'server_uuid', @@GLOBAL.server_uuid,
	'databases', COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT(
		'name', SCHEMA_NAME, 'charset', DEFAULT_CHARACTER_SET_NAME, 'collation', DEFAULT_COLLATION_NAME
	)) FROM sample), JSON_ARRAY())
)`

func queryMySQLCatalog(ctx context.Context, source mysqlInventorySource, work databaseCatalogWork) (*databaseCatalogPage, error) {
	statement := fmt.Sprintf(mysqlCatalogStatement, hex.EncodeToString([]byte(work.After)),
		hex.EncodeToString([]byte(work.Filter)), databaseCatalogPageSize+1)
	raw, err := runMySQLRead(ctx, source, statement)
	if err != nil {
		return nil, err
	}
	var result struct {
		ServerUUID string          `json:"server_uuid"`
		Databases  []MySQLDatabase `json:"databases"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) || result.ServerUUID != source.ServerUUID ||
		result.Databases == nil || len(result.Databases) > databaseCatalogPageSize+1 {
		return nil, errObservation
	}
	slices.SortFunc(result.Databases, func(a, b MySQLDatabase) int { return strings.Compare(a.Name, b.Name) })
	if !validMySQLDatabaseRows(result.Databases, work.After) {
		return nil, errObservation
	}
	more := len(result.Databases) > databaseCatalogPageSize
	rows := result.Databases[:min(databaseCatalogPageSize, len(result.Databases))]
	return &databaseCatalogPage{MySQLDatabases: &rows, More: more}, nil
}
