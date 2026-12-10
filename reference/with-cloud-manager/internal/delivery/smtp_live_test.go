package delivery

import (
	"errors"
	"os"
	"testing"

	"with-cloud-manager/internal/alerts"
)

func TestAcceptanceSMTPProjectAlerts(t *testing.T) {
	address, mode, caFile := os.Getenv("CMP_TEST_SMTP_ADDRESS"), os.Getenv("CMP_TEST_SMTP_MODE"), os.Getenv("CMP_TEST_SMTP_CA")
	if address == "" || caFile == "" {
		t.Skip("requires a disposable SMTP relay")
	}
	db, ctx := openDeliveryTestDB(t), t.Context()
	if err := MigrateSMTP(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := alerts.MigrateInstancePowerDrift(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := alerts.MigrateInventoryResolution(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('mail-tenant');
		INSERT INTO cmp_projects VALUES ('mail-tenant','mail-project'),('mail-tenant','elsewhere');
		UPDATE cmp_project_alert_checks SET next_at=now()+interval '1 day' WHERE project_id='elsewhere';
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		    VALUES ('mail-tenant','actor','service','fixture','actor');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		    VALUES ('mail-tenant','acct','mail-project','aws-ec2','fixture/mail','aws:mail','write_enabled');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds,failures,last_outcome,
		    last_finished_at,last_verified_failure_at,last_verified_failure_revision)
		    VALUES ('mail-tenant','acct','us-east-1','instance',300,3,'failure',statement_timestamp(),statement_timestamp(),1);`)
	profile := SMTPConfig{Address: address, TLSMode: mode, CAFile: caFile, From: "sender@example.invalid",
		To: []string{"recipient@example.invalid"}, Username: os.Getenv("CMP_TEST_SMTP_USERNAME"), Password: os.Getenv("CMP_TEST_SMTP_PASSWORD")}
	cfg := Config{ID: "project-alert-mail", Tenant: "mail-tenant", Project: "mail-project", IncludeAlerts: true, SMTP: &profile}
	dest, err := NewDestination(cfg)
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	if err := store.Register(ctx, dest); err != nil {
		t.Fatal(err)
	}
	profile.To = []string{"other@example.invalid"}
	changed, err := NewDestination(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, changed); !errors.Is(err, ErrBinding) {
		t.Fatal("changed recipients unexpectedly retained the old destination binding")
	}
	if _, err := store.BackfillTerminalEvents(ctx, dest, ReceiptCoverage{}, 10); !errors.Is(err, ErrBinding) {
		t.Fatal("mail must reject terminal operation backfill")
	}
	exec(`INSERT INTO cmp_instance_operations
		    (operation_id,tenant_id,project_id,principal_id,account_id,region,resource_kind,action,status,idempotency_key,
		    request_hash,credential_revision,membership_revision,ownership_revision)
		    VALUES ('mail-op','mail-tenant','mail-project','actor','acct','us-east-1','instance','create','failed',
		    'mail-operation',decode(repeat('00',32),'hex'),1,1,0);
		INSERT INTO cmp_instance_operation_events (operation_id,status) VALUES ('mail-op','failed');`)
	publisher, err := NewPublisher(ctx, store, []Destination{dest}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := publisher.step(ctx, PublisherLive); worked || err != nil {
		t.Fatalf("mail should not process operation events: worked=%t err=%v", worked, err)
	}
	evaluator := alerts.NewStore(db)
	if worked, err := evaluator.EvaluateNext(ctx); !worked || err != nil {
		t.Fatalf("evaluate mail alert worked=%t err=%v", worked, err)
	}
	if worked, err := publisher.step(ctx, PublisherLive); !worked || err != nil {
		t.Fatalf("open mail delivery worked=%t err=%v", worked, err)
	}
	exec(`UPDATE cmp_project_alerts SET resolved_at=statement_timestamp(), revision=revision+1 WHERE rule='scan_failures';`)
	if worked, err := publisher.step(ctx, PublisherLive); !worked || err != nil {
		t.Fatalf("recovery mail delivery worked=%t err=%v", worked, err)
	}
	var opened, resolved int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE event_type='project.alert.opened'),
		count(*) FILTER(WHERE event_type='project.alert.resolved') FROM cmp_operation_event_outbox
		WHERE sink_id='project-alert-mail' AND delivered_at IS NOT NULL AND attempts=1 AND http_status IS NULL`).Scan(&opened, &resolved); err != nil || opened != 1 || resolved != 1 {
		t.Fatalf("SMTP delivery receipts opened=%d resolved=%d err=%v", opened, resolved, err)
	}
}
