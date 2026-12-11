package delivery

import (
	"strings"
	"testing"
)

func TestMySQLPITRReadsOnlyTheSnapshotAnchor(t *testing.T) {
	input := "SET NAMES utf8mb4;\n" +
		"-- CHANGE REPLICATION SOURCE TO SOURCE_LOG_FILE='binlog.000003', SOURCE_LOG_POS=256;\n"
	name, position, err := findMySQLPITRAnchor(strings.NewReader(input))
	if err != nil || name != "binlog.000003" || position != 256 {
		t.Fatalf("unexpected source anchor: %q %d %v", name, position, err)
	}
	legacy := "-- CHANGE MASTER TO MASTER_LOG_FILE='binlog.000003', MASTER_LOG_POS=256;\n"
	name, position, err = findMySQLPITRAnchor(strings.NewReader(legacy))
	if err != nil || name != "binlog.000003" || position != 256 {
		t.Fatalf("unexpected legacy source anchor: %q %d %v", name, position, err)
	}
	for _, malformed := range []string{
		strings.Replace(input, "256", "1", 1),
		strings.Replace(input, "-- CHANGE", "CHANGE", 1),
	} {
		if _, _, err := findMySQLPITRAnchor(strings.NewReader(malformed)); err == nil {
			t.Fatal("unverified source anchor was admitted")
		}
	}
}
