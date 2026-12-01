package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/handlers/admissionarchive"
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
		WHERE o.sink_id='archive' AND o.event_type=$1 AND e.operation_id=$2`, delivery.AdmissionTopic, op.ID).Scan(&body, &deliveryID, &sequence)
	if err != nil {
		t.Fatal(err)
	}
	var event delivery.AdmissionEvent
	if err := json.Unmarshal(body, &event); err != nil {
		t.Fatal(err)
	}
	if event.OperationID != op.ID || event.AdmissionID != "cmp-op-admission-v1:"+op.ID ||
		event.DeliveryID != deliveryID || event.Sequence != sequence || event.Type != delivery.AdmissionTopic || event.SchemaVersion != 1 ||
		event.Tenant != scope.Tenant || event.Project != scope.Project || event.Status != "awaiting_approval" ||
		event.Account != op.Account || event.Region != op.Region || event.Action != op.Action ||
		event.ResourceKind != string(op.ResourceKind) || !event.AcceptedAt.Equal(op.CreatedAt) || event.OccurredAt.Before(op.CreatedAt) {
		t.Fatalf("incorrect admission event: %+v", event)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || len(fields) != 15 {
		t.Fatalf("unexpected admission payload fields: %d, %v", len(fields), err)
	}
}

func TestAcceptanceOperationAdmissionResourceEvents(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	fixture := seedPITRPower(t, db)
	archiveDB := dbtest.Open(t)
	archive := delivery.NewAdmissionArchive(archiveDB)
	if err := archive.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	binding := delivery.ArchiveBinding{Source: "resource-fixture", Sink: "pitr-fixture", Tenant: "tenant", Project: "project",
		Secret: "fixture-admission-target-key-more-than-32-bytes"}
	handler, err := admissionarchive.New(archive, []delivery.ArchiveBinding{binding})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	config := delivery.Config{ID: binding.Sink, Tenant: binding.Tenant, Project: binding.Project,
		Endpoint: server.URL + "/events", Secret: binding.Secret, IncludeAdmissions: true}
	store := delivery.NewStore(db)
	register := func(version int, want error) delivery.Destination {
		t.Helper()
		config.AdmissionSchemaVersion = version
		dest, err := delivery.NewDestination(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Register(ctx, dest); !errors.Is(err, want) {
			t.Fatalf("register schema %d: %v, want %v", version, err, want)
		}
		return dest
	}
	register(0, nil)
	legacy := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "legacy-admission")
	body := func(id string) []byte {
		t.Helper()
		var raw []byte
		if err := db.QueryRowContext(ctx, `SELECT o.body FROM cmp_operation_event_outbox AS o
			JOIN cmp_instance_operation_events AS e ON e.event_id=o.admission_sequence
			WHERE o.sink_id=$1 AND e.operation_id=$2`, binding.Sink, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	legacyBody := body(legacy.ID)
	pitrExec(t, db, "DELETE FROM cmp_migrations WHERE version=$1", dbschema.OperationAdmissionTargetsMigration)
	register(2, delivery.ErrBinding)
	pitrExec(t, db, "INSERT INTO cmp_migrations(version) VALUES ($1)", dbschema.OperationAdmissionTargetsMigration)
	register(2, nil)
	register(0, nil)
	pitrExec(t, db, `WITH s AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'volume',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,$3,'fixture-volume','available',1 FROM s`, fixture.provider, fixture.region, fixture.volumeID())
	operationsStore := operations.NewStore(db)
	scope := identity.Scope{Tenant: binding.Tenant, Project: binding.Project}
	input := operations.Input{Account: fixture.provider, Region: fixture.region, Action: "attach-volume", AssetID: pitrParkedInstance,
		VolumeID: fixture.volumeID(), VolumeRevision: 1}
	op, err := operationsStore.Submit(ctx, pitrServiceToken, scope, "typed-admission", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := operationsStore.Submit(ctx, pitrServiceToken, scope, "typed-admission", 1, input); err != nil || replay.ID != op.ID {
		t.Fatalf("resource admission was not idempotent: %v", err)
	}
	resourceBody := body(op.ID)
	dest := register(1, nil)
	if !bytes.Equal(body(legacy.ID), legacyBody) || !bytes.Equal(body(op.ID), resourceBody) {
		t.Fatal("changing the sink version modified queued admission bodies")
	}
	receiver := pitrEventReceiver{db: archiveDB, server: server, destination: dest}
	receiver.publish(t, db)
	archived, err := archive.Lookup(ctx, binding.Source, []string{legacy.ID, op.ID})
	if err != nil || len(archived) != 2 {
		t.Fatalf("could not read both schema versions: count=%d err=%v", len(archived), err)
	}
	for _, receipt := range archived {
		if receipt.ConfirmedAt == nil || receipt.AdmissionID != "cmp-op-admission-v1:"+receipt.OperationID {
			t.Fatal("archived evidence lost its stable admission identity or durability confirmation")
		}
		if receipt.OperationID == legacy.ID {
			if receipt.SchemaVersion != 1 || receipt.AssetID != nil || receipt.VolumeID != nil {
				t.Fatal("legacy event acquired new fields after registration")
			}
		} else if receipt.OperationID != op.ID || receipt.SchemaVersion != 2 || receipt.Action != input.Action ||
			receipt.AssetID == nil || *receipt.AssetID != input.AssetID || receipt.VolumeID == nil || *receipt.VolumeID != input.VolumeID {
			t.Fatal("archive lost the original instance or volume binding")
		}
	}
}
