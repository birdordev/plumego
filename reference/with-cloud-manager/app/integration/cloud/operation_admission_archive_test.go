package cloudtest

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceOperationAdmissionArchive(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	fixture := seedPITRPower(t, db)
	api := pitrAPI(t, db)
	store := delivery.NewStore(db)
	pitrExec(t, db, `INSERT INTO cmp_tenants VALUES ('other');
		INSERT INTO cmp_projects VALUES ('tenant','sibling'),('other','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			VALUES ('tenant','reviewer','service','fixture','reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			VALUES ('tenant','project','reviewer','approver');
		INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project','start')`)
	const reviewerToken = "fixture-admission-archive-reviewer-token"
	reviewerHash := sha256.Sum256([]byte(reviewerToken))
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','reviewer',now()+interval '5 minutes')`, reviewerHash[:])
	cfg := delivery.Config{ID: "archive", Tenant: "tenant", Project: "project", Endpoint: "https://receiver.invalid/events",
		Secret: strings.Repeat("X", 32), IncludeAdmissions: true, IncludeChangeTickets: true}
	register := func(cfg delivery.Config, want error) {
		t.Helper()
		destination, err := delivery.NewDestination(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Register(ctx, destination); !errors.Is(err, want) {
			t.Fatalf("register %s returned %v, want %v", cfg.ID, err, want)
		}
	}
	pitrExec(t, db, "DELETE FROM cmp_migrations WHERE version=$1", dbschema.OperationAdmissionArchiveMigration)
	register(cfg, delivery.ErrBinding)
	pitrExec(t, db, "INSERT INTO cmp_migrations(version) VALUES ($1)", dbschema.OperationAdmissionArchiveMigration)
	register(cfg, nil)
	foreign := cfg
	foreign.Tenant = "other"
	register(foreign, delivery.ErrBinding)
	foreign.ID = "foreign"
	register(foreign, nil)
	sibling := cfg
	sibling.ID, sibling.Project = "sibling", "sibling"
	register(sibling, nil)
	ordinary := cfg
	ordinary.ID, ordinary.IncludeAdmissions = "ordinary", false
	register(ordinary, nil)

	const requestKey = "fixture-original-admission"
	op := submitPITRPower(t, api, fixture, "start", requestKey)
	if op.Status != "awaiting_approval" {
		t.Fatalf("expected approval hold, got %s", op.Status)
	}
	if retry := submitPITRPower(t, api, fixture, "start", requestKey); retry.ID != op.ID {
		t.Fatalf("idempotent submission forked operation %s", retry.ID)
	}

	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	operationsStore := operations.NewStore(db)
	approved, err := operationsStore.Approve(ctx, reviewerToken, scope, op.ID, operations.Approval{Decision: "approve"})
	if err != nil || approved.Status != "queued" {
		t.Fatalf("could not move approved operation to queue: %s, %v", approved.Status, err)
	}

	// Fail after inserting the first event but before committing the queued operation.
	pitrExec(t, db, "ALTER TABLE cmp_operation_tasks ADD CONSTRAINT fixture_reject_queued CHECK (false) NOT VALID")
	pitrExec(t, db, "DELETE FROM cmp_instance_approval_rules WHERE tenant_id='tenant' AND project_id='project'")
	const parkedKey = "fixture-rolled-back-admission"
	if _, err := operationsStore.Submit(ctx, pitrServiceToken, scope, parkedKey, 1,
		operations.Input{Account: fixture.provider, Region: fixture.region, AssetID: pitrParkedInstance, Action: "start"}); err == nil {
		t.Fatal("queue failure did not roll back submission")
	}
	pitrExec(t, db, "ALTER TABLE cmp_operation_tasks DROP CONSTRAINT fixture_reject_queued")
	cfg.IncludeAdmissions = false
	register(cfg, nil)
	second, err := operationsStore.Submit(ctx, pitrServiceToken, scope, parkedKey, 1,
		operations.Input{Account: fixture.provider, Region: fixture.region, AssetID: pitrParkedInstance, Action: "start"})
	if err != nil || second.Status != "queued" || second.ID == op.ID {
		t.Fatalf("could not reuse rolled-back key after opt-out: %s, %v", second.Status, err)
	}

	var total int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_operation_event_outbox").Scan(&total); err != nil || total != 1 {
		t.Fatalf("unexpected outbox rows after approval, rollback and opt-out: %d, %v", total, err)
	}
	var body []byte
	var deliveryID, sequence string
	err = db.QueryRowContext(ctx, `SELECT o.body,o.public_id::text,e.event_id::text
		FROM cmp_operation_event_outbox o JOIN cmp_instance_operation_events e ON e.event_id=o.admission_sequence
		WHERE o.sink_id='archive' AND o.event_type=$1 AND e.operation_id=$2`, admissionTopic, op.ID).Scan(&body, &deliveryID, &sequence)
	if err != nil {
		t.Fatal(err)
	}
	var event admissionDelivery
	if err := json.Unmarshal(body, &event); err != nil {
		t.Fatal(err)
	}
	if event.ID != op.ID || event.AdmissionID != "cmp-op-admission-v1:"+op.ID ||
		event.DeliveryID != deliveryID || event.Sequence != sequence || event.Type != admissionTopic || event.SchemaVersion != 1 ||
		event.Tenant != scope.Tenant || event.Project != scope.Project || event.Status != "awaiting_approval" ||
		event.Account != op.Account || event.Region != op.Region || event.Action != op.Action ||
		event.ResourceKind != string(op.ResourceKind) || !event.AcceptedAt.Equal(op.CreatedAt) || event.OccurredAt.Before(op.CreatedAt) {
		t.Fatalf("incorrect admission event: %+v", event)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || len(fields) != 15 || event.ProviderRequestID != nil {
		t.Fatalf("unexpected admission payload fields: %d, %v", len(fields), err)
	}
}
