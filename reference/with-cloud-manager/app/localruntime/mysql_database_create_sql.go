package localruntime

import (
	"encoding/hex"
	"fmt"
)

const mysqlReceiptTable = "_plumego_schema_receipt"

func mysqlDatabaseCreateSQL(source mysqlInventorySource, plan OperationPlan, marker string) string {
	schema := "`" + plan.Resource + "`"
	create := "CREATE DATABASE " + schema + " CHARACTER SET utf8mb4 COLLATE " + plan.Source
	receipt := fmt.Sprintf("CREATE TABLE %s.%s (receipt_id TINYINT NOT NULL PRIMARY KEY) ENGINE=InnoDB COMMENT='%s'",
		schema, mysqlReceiptTable, marker)
	return fmt.Sprintf(`
SET SESSION lock_wait_timeout=3;
SET @plumego_allowed = (BINARY @@GLOBAL.server_uuid='%s' AND %s);
SET @plumego_statement = IF(@plumego_allowed, CONVERT(UNHEX('%s') USING utf8mb4), 'DO 0');
PREPARE plumego_ddl FROM @plumego_statement;
EXECUTE plumego_ddl;
DEALLOCATE PREPARE plumego_ddl;
SET @plumego_statement = IF(@plumego_allowed, CONVERT(UNHEX('%s') USING utf8mb4), 'DO 0');
PREPARE plumego_ddl FROM @plumego_statement;
EXECUTE plumego_ddl;
DEALLOCATE PREPARE plumego_ddl;
SELECT IF(@plumego_allowed, 'committed', 'not_sent');
`, source.ServerUUID, mysqlDatabaseAvailable("'"+plan.Resource+"'", "'"+plan.Source+"'"),
		hex.EncodeToString([]byte(create)), hex.EncodeToString([]byte(receipt)))
}

func mysqlDatabaseReadbackSQL(source mysqlInventorySource, plan OperationPlan, marker string) string {
	return fmt.Sprintf(`
SELECT /*+ MAX_EXECUTION_TIME(4000) */ BINARY @@GLOBAL.server_uuid='%s' AND EXISTS (
	SELECT 1 FROM information_schema.SCHEMATA s
	JOIN information_schema.TABLES t ON BINARY t.TABLE_SCHEMA=BINARY s.SCHEMA_NAME
	WHERE BINARY s.SCHEMA_NAME='%s' AND s.DEFAULT_CHARACTER_SET_NAME='utf8mb4'
	  AND s.DEFAULT_COLLATION_NAME='%s' AND BINARY t.TABLE_NAME='%s' AND t.ENGINE='InnoDB'
	  AND t.TABLE_TYPE='BASE TABLE' AND BINARY t.TABLE_COMMENT='%s'
)
`, source.ServerUUID, plan.Resource, plan.Source, mysqlReceiptTable, marker)
}
