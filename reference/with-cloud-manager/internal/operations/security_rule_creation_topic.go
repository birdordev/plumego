package operations

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const SecurityRuleIPv6Migration = "0362_security_rule_ipv6"
const securityRuleIPv6Topic = "cmp.network.security-rule-ipv6.v1"

func MigrateSecurityRuleIPv6(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, SecurityRuleIPv6Migration)
}

func securityRuleCreateTopic(rule provider.SecurityRule) string {
	if rule.Family() == "IPv6" {
		return securityRuleIPv6Topic
	}
	return topic
}

func securityRuleEnqueueTopic(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var encoded []byte
	if err := tx.QueryRowContext(ctx, `SELECT rule_spec FROM cmp_network_intents WHERE operation_id=$1`, id).Scan(&encoded); err != nil {
		return "", err
	}
	var rule provider.SecurityRule
	if err := json.Unmarshal(encoded, &rule); err != nil {
		return "", err
	}
	if !rule.Valid() {
		return "", ErrConflict
	}
	return securityRuleCreateTopic(rule), nil
}
