package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudIPv6SecurityRuleLifecycle(t *testing.T) {
	testPublicCloudNetworkCreation(t, provider.SecurityGroupRule, true)
}

func assertSecurityRuleTask(t *testing.T, db *sql.DB, id string, ipv6, checkLease bool) {
	t.Helper()
	want := "cmp.instance.v1"
	if ipv6 {
		want = "cmp.network.security-rule-ipv6.v1"
	}
	var topic string
	var leased bool
	err := db.QueryRowContext(t.Context(), `SELECT topic,first_lease_at IS NOT NULL FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&topic, &leased)
	if err != nil || topic != want || (checkLease && !leased) {
		t.Fatalf("security rule task topic=%q want=%q leased=%t required=%t err=%v", topic, want, leased, checkLease, err)
	}
}
