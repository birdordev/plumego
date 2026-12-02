package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const DNSCNAMEMigration = "0259_dns_cname_operations"
const dnsCNAMETopic = "cmp.dns.cname.v1"
const DNSMXMigration = "0260_dns_mx_operations"
const dnsMXTopic = "cmp.dns.mx.v1"
const DNSTXTMigration = "0266_dns_txt_operations"
const dnsTXTTopic = "cmp.dns.txt.v1"

func MigrateDNSCNAME(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DNSCNAMEMigration)
}

func MigrateDNSMX(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DNSMXMigration)
}

func MigrateDNSTXT(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DNSTXTMigration)
}

func operationTaskTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	if op.Action == createCacheBackup && op.ResourceKind == provider.CacheInstance {
		return cacheBackupTopic, nil
	}
	switch op.ResourceKind {
	case provider.DNSZone:
		return dnsEnqueueTopic(ctx, tx, op)
	case provider.LoadBalancer:
		return loadBalancerEnqueueTopic(ctx, tx, op)
	default:
		return topic, nil
	}
}

func dnsEnqueueTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	var query string
	switch op.Action {
	case createDNSRecord:
		query = "SELECT spec->>'type' FROM cmp_dns_record_creation_intents WHERE operation_id=$1"
	case setDNSRecordStatus:
		query = "SELECT record->>'type' FROM cmp_dns_record_status_intents WHERE operation_id=$1"
	case updateDNSRecord:
		query = "SELECT record->>'type' FROM cmp_dns_record_update_intents WHERE operation_id=$1"
	case deleteDNSRecord:
		query = "SELECT record->>'type' FROM cmp_dns_record_deletion_intents WHERE operation_id=$1"
	default:
		return topic, nil
	}
	var recordType string
	if err := tx.QueryRowContext(ctx, query, op.ID).Scan(&recordType); err != nil {
		return "", err
	}
	return dnsRecordTaskTopic(recordType), nil
}

func dnsRecordTaskTopic(recordType string) string {
	switch recordType {
	case "CNAME":
		return dnsCNAMETopic
	case "MX":
		return dnsMXTopic
	case provider.DNSTXTRecordType:
		return dnsTXTTopic
	default:
		return topic
	}
}

func dnsTaskMatches(w *work, recordType string) bool {
	return w.queueTopic == "" || w.queueTopic == dnsRecordTaskTopic(recordType)
}
