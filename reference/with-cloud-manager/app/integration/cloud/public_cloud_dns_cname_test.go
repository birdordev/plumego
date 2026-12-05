package cloudtest

import (
	"database/sql"
	"testing"
)

func TestAcceptancePublicCloudDNSCNAME(t *testing.T) {
	for _, f := range dnsCreationFixtures() {
		f.alias = true
		t.Run(f.command+"/create", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSCreation(t, f)
		})
	}
	for _, f := range dnsStatusFixtures() {
		f.alias = true
		t.Run(f.command+"/status", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSStatus(t, f)
		})
	}
	for _, f := range dnsStatusFixtures() {
		f.alias = true
		t.Run(f.command+"/update", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSUpdate(t, &dnsUpdateFixture{dnsStatusFixture: f})
		})
	}
	for _, f := range dnsStatusFixtures() {
		f.alias = true
		t.Run(f.command+"/delete", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSDeletion(t, &dnsDeletionFixture{dnsStatusFixture: f})
		})
	}
}

func assertDNSRecordTaskTopic(t *testing.T, db *sql.DB, id, recordType string) {
	t.Helper()
	expected := "cmp.instance.v1"
	switch recordType {
	case "CNAME":
		expected = "cmp.dns.cname.v1"
	case "MX":
		expected = "cmp.dns.mx.v1"
	case "TXT":
		expected = "cmp.dns.txt.v1"
	case "CAA":
		expected = "cmp.dns.caa.v1"
	}
	var topic string
	if err := db.QueryRowContext(t.Context(), `SELECT topic FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&topic); err != nil || topic != expected {
		t.Fatalf("DNS operation queue topic=%s want=%s err=%v", topic, expected, err)
	}
}
