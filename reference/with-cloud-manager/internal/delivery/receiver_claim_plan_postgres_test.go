package delivery

import (
	"encoding/json"
	"testing"

	"with-cloud-manager/migrations"
)

type claimPlanNode struct {
	Relation  string          `json:"Relation Name"`
	Rows      float64         `json:"Actual Rows"`
	Loops     float64         `json:"Actual Loops"`
	Filtered  float64         `json:"Rows Removed by Filter"`
	Rechecked float64         `json:"Rows Removed by Index Recheck"`
	Children  []claimPlanNode `json:"Plans"`
}

func (p claimPlanNode) examinedOutboxRows() float64 {
	var rows float64
	if p.Relation == "cmp_operation_event_outbox" {
		rows = (p.Rows + p.Filtered + p.Rechecked) * p.Loops
	}
	for _, child := range p.Children {
		rows += child.examinedOutboxRows()
	}
	return rows
}

func TestAcceptancePublisherClaimPlanWithHotBacklog(t *testing.T) {
	db, ctx := openDeliveryTestDB(t), t.Context()
	seedReceiverTurns(t, db)
	if err := MigrateDeliveryLaneIndex(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_event_sinks SET enabled=false WHERE sink_id='b-quiet';
		INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,
			region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		SELECT label,'tenant','project','operator',scope_id,'vm','account','us-east-1','start','succeeded',label,
			decode(repeat('00',32),'hex'),1,1,1
		FROM cmp_inventory_scopes CROSS JOIN LATERAL (
			SELECT 'op-'||i AS label FROM generate_series(1,20001) AS i
		) AS ops;
		INSERT INTO cmp_instance_operation_events (operation_id,status,recorded_at)
		SELECT operation_id,'succeeded',statement_timestamp()-interval '1 hour'
		FROM cmp_instance_operations WHERE operation_id<>'op-20001' ORDER BY operation_id;
		UPDATE cmp_operation_event_sinks SET enabled=true WHERE sink_id='b-quiet';
		INSERT INTO cmp_instance_operation_events (operation_id,status) VALUES ('op-20001','succeeded');
		UPDATE cmp_event_receiver_turns SET last_claimed_at=clock_timestamp() WHERE sink_id='a-hot';
		ANALYZE cmp_operation_event_outbox;
		ANALYZE cmp_operation_event_sinks;
		ANALYZE cmp_event_receiver_turns;`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL plan_cache_mode=force_generic_plan`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `PREPARE delivery_claim_plan(text[],integer,text,boolean) AS `+migrations.EventDeliveryClaim()); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name, args, wantReceiver string
	}{
		{"cold receiver with backlog", `ARRAY['a-hot','b-quiet'],10,'plan-fixture',false`, "b-quiet"},
		{"hot receiver alone", `ARRAY['a-hot'],10,'plan-fixture',false`, "a-hot"},
		{"empty backfill lane", `ARRAY['a-hot','b-quiet'],10,'plan-fixture',true`, ""},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if _, err := tx.ExecContext(ctx, `SAVEPOINT before_claim`); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT before_claim; RELEASE SAVEPOINT before_claim`); err != nil {
					t.Error(err)
				}
			}()
			var raw []byte
			if err := tx.QueryRowContext(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) EXECUTE delivery_claim_plan(`+scenario.args+`)`).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var result []struct{ Plan claimPlanNode }
			if err := json.Unmarshal(raw, &result); err != nil || len(result) != 1 {
				t.Fatalf("could not parse the executed claim plan: %v", err)
			}
			if rows := result[0].Plan.examinedOutboxRows(); rows > 32 {
				t.Fatalf("claim examined %.1f outbox rows for a bounded receiver lookup", rows)
			}
			var receiver string
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(sink_id),'') FROM cmp_operation_event_outbox WHERE lease_token='plan-fixture'`).Scan(&receiver); err != nil || receiver != scenario.wantReceiver {
				t.Fatalf("claim selected %q, want %q, error = %v", receiver, scenario.wantReceiver, err)
			}
		})
	}
}
