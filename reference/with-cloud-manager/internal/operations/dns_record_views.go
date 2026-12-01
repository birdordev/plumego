package operations

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/provider"
)

func readDNSOperationIntent(ctx context.Context, tx *sql.Tx, op *Operation) error {
	switch op.Action {
	case createDNSRecord:
		var intent DNSRecordCreationView
		err := tx.QueryRowContext(ctx, `SELECT i.zone_name,i.record_id,i.spec->>'name',i.spec->>'type',
			CASE WHEN i.spec->>'type'=$2 THEN '' ELSE i.spec->>'value' END,
			(i.spec->>'ttl')::integer,(a.provider='alibaba-ecs' AND i.record_id='')
			FROM cmp_dns_record_creation_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
			JOIN cmp_cloud_accounts AS a USING(tenant_id,account_id) WHERE i.operation_id=$1`, op.ID, provider.DNSTXTRecordType).
			Scan(&intent.ZoneName, &intent.RecordID, &intent.Name, &intent.Type, &intent.Value, &intent.TTL, &intent.NeedsRecordID)
		if err != nil {
			return err
		}
		op.DNSRecordCreationIntent = &intent
	case deleteDNSRecord:
		var intent DNSRecordDeletionView
		var encoded []byte
		if err := tx.QueryRowContext(ctx, `SELECT zone_name,record FROM cmp_dns_record_deletion_intents
			WHERE operation_id=$1`, op.ID).Scan(&intent.ZoneName, &encoded); err != nil {
			return err
		}
		if err := json.Unmarshal(encoded, &intent.Record); err != nil {
			return err
		}
		intent.Record = intent.Record.DNSRecordView()
		op.DNSRecordDeletionIntent = &intent
	case updateDNSRecord:
		return readDNSUpdateIntent(ctx, tx, op)
	case setDNSRecordStatus:
		var intent DNSRecordStatusView
		err := tx.QueryRowContext(ctx, `SELECT zone_name,record->>'id',record->>'name',record->>'status',enabled
			FROM cmp_dns_record_status_intents WHERE operation_id=$1`, op.ID).
			Scan(&intent.ZoneName, &intent.RecordID, &intent.Name, &intent.Current, &intent.Enabled)
		if err != nil {
			return err
		}
		op.DNSRecordStatusIntent = &intent
	}
	return nil
}

func readDNSUpdateIntent(ctx context.Context, tx *sql.Tx, op *Operation) error {
	var intent DNSRecordUpdateView
	var original, desired []byte
	if err := tx.QueryRowContext(ctx, `SELECT zone_name,record,
		CASE WHEN record->>'type'=$2 THEN '[]'::jsonb ELSE target_values END,
		CASE WHEN record->>'type'=$2 THEN jsonb_array_length(target_values) ELSE 0 END,target_ttl
		FROM cmp_dns_record_update_intents WHERE operation_id=$1`, op.ID, provider.DNSTXTRecordType).
		Scan(&intent.ZoneName, &original, &desired, &intent.TargetValueCount, &intent.TTL); err != nil {
		return err
	}
	if err := json.Unmarshal(original, &intent.Record); err != nil {
		return err
	}
	if err := json.Unmarshal(desired, &intent.Values); err != nil {
		return err
	}
	intent.Record = intent.Record.DNSRecordView()
	op.DNSRecordUpdateIntent = &intent
	return nil
}
