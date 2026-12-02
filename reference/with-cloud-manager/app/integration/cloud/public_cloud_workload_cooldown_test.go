package cloudtest

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func assertWorkloadCooldown(t *testing.T, db *sql.DB, id, status string, attempts int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	for {
		var operationState, queueState string
		var recordedAttempts int
		var delayed bool
		err := db.QueryRowContext(t.Context(), `SELECT o.status,q.state,t.attempts,q.available_at>clock_timestamp()+interval '60 seconds'
			FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
			JOIN cmp_operation_queue_snapshot AS q ON q.operation_id=o.operation_id WHERE o.operation_id=$1`, id).
			Scan(&operationState, &queueState, &recordedAttempts, &delayed)
		if err == nil && operationState == status && queueState == "deferred" && recordedAttempts == attempts && delayed {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Retry-After not honored: operation=%s queue=%s attempts=%d delayed=%t error=%v", operationState, queueState, recordedAttempts, delayed, err)
		case <-poll.C:
		}
	}
}

func releaseWorkloadCooldown(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	result, err := db.ExecContext(t.Context(), `UPDATE cmp_workload_operation_cooldowns AS c SET retry_at=clock_timestamp()
		FROM cmp_instance_operations AS o WHERE o.operation_id=$1 AND (c.scope_id,c.external_id)=(o.scope_id,o.external_id)`, id)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("expected one cluster cooldown, got %d: %v", n, err)
	}
	expediteWorkloadScale(t, db, id)
}

func assertWorkloadCooldownScope(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	const otherCluster, volume = "fixture-other-cluster-operation", "fixture-volume-operation"
	result, err := tx.ExecContext(ctx, `WITH source AS MATERIALIZED (
			SELECT * FROM cmp_instance_operations WHERE operation_id=$1
		), other_cluster AS (
			INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,'fixture-other-cluster','fixture-other-cluster','active',1 FROM source
			RETURNING scope_id,external_id
		), other_targets AS (
			SELECT scope_id,external_id,$2::text AS id,'restart-workload' AS action,'kubernetes-cluster' AS kind FROM other_cluster
			UNION ALL
			SELECT s.scope_id,'fixture-volume',$3::text,'resize-volume','volume'
			FROM source AS o JOIN cmp_inventory_scopes AS s USING (tenant_id,account_id,region) WHERE s.kind='volume'
		)
		INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,region,
			action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,resource_kind)
		SELECT a.id,o.tenant_id,o.project_id,o.principal_id,a.scope_id,a.external_id,o.account_id,o.region,
			a.action,'queued',a.id,o.request_hash,o.credential_revision,o.membership_revision,o.ownership_revision,a.kind
		FROM source AS o CROSS JOIN other_targets AS a`, id, otherCluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 2 {
		t.Fatalf("expected two additional targets in the same account, got %d: %v", n, err)
	}
	var onlySourceBlocked bool
	err = tx.QueryRowContext(ctx, `SELECT array_agg(task_id ORDER BY task_id)=ARRAY[$1]::text[]
		FROM cmp_operation_cooldown_blocked_claims WHERE task_id IN ($1,$2,$3)`, id, otherCluster, volume).Scan(&onlySourceBlocked)
	if err != nil || !onlySourceBlocked {
		t.Fatalf("Kubernetes cooldown reached another cluster or cloud action: %t, %v", onlySourceBlocked, err)
	}
}
