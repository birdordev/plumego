package apitest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePostgresAccessCatalog(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	root := diagnosticsSite + "/postgres-catalog"
	publish := func(sequence int64, access, details bool) {
		t.Helper()
		items := []localruntime.Resource{{ID: "postgres-instance/main", Kind: "postgres-instance", Name: "main", State: "running",
			PostgresInventory: &localruntime.PostgresInventory{Status: "observed", Generation: strings.Repeat("a", 64),
				AccessCatalog: access, AccessDetails: details, CheckedAt: time.Now().UTC(),
				Instance: &localruntime.PostgresInstanceInventory{Version: 180004, Databases: []localruntime.PostgresDatabase{}}}}}
		send("PUT", diagnosticsSite+"/observation", "agent", workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &items}), 200, nil)
	}
	publish(1, false, false)
	send("POST", root+"/reads", "viewer", `{"instance":"main","view":"roles"}`, 409, nil)
	publish(2, true, false)
	send("POST", root+"/reads", "viewer", `{"instance":"main","view":"grants","database_name":"orders"}`, 400, nil)
	var request struct{ ID string }
	send("POST", root+"/reads", "viewer", `{"instance":"main","view":"grants","database_oid":123,"database_name":"orders"}`, 201, &request)
	var claim struct {
		Work *struct {
			ID, Lease, View, After string
			DatabaseOID            uint32 `json:"database_oid"`
			DatabaseName           string `json:"database_name"`
		}
	}
	send("POST", root+"/claim", "agent", "", 200, &claim)
	if claim.Work != nil {
		t.Fatal("legacy connector claimed an ACL query")
	}
	send("POST", root+"/claim?access=1", "agent2", "", 403, nil)
	send("POST", root+"/claim?access=1", "agent", "", 200, &claim)
	if claim.Work == nil || claim.Work.ID != request.ID || claim.Work.View != "grants" ||
		claim.Work.DatabaseOID != 123 || claim.Work.DatabaseName != "orders" {
		t.Fatalf("grant target was lost: %+v", claim.Work)
	}
	receipt := func(page map[string]any, status int) {
		t.Helper()
		send("PUT", root+"/receipts/"+claim.Work.ID, "agent", workspaceJSON(t,
			map[string]any{"lease": claim.Work.Lease, "status": "ready", "page": page}), status, nil)
	}
	receipt(map[string]any{"databases": []any{}, "more": false}, 400)
	grants := make([]map[string]any, 50)
	for i := range grants {
		grants[i] = map[string]any{"grantee_oid": i + 1, "grantee": fmt.Sprintf("role-%02d", i+1), "grantor_oid": 9,
			"grantor": "owner", "privilege": "CONNECT", "grant_option": false}
	}
	receipt(map[string]any{"databases": nil, "grants": grants, "more": true}, 200)
	send("GET", root+"/reads/"+request.ID, "reviewer", "", 404, nil)
	send("GET", root+"/reads/"+request.ID, "viewer", "", 200, nil)
	send("POST", root+"/reads", "viewer", workspaceJSON(t, map[string]any{
		"instance": "main", "view": "roles", "previous": request.ID,
	}), 409, nil)
	send("POST", root+"/reads", "viewer", workspaceJSON(t, map[string]any{
		"instance": "main", "view": "grants", "database_oid": 124, "database_name": "other", "previous": request.ID,
	}), 409, nil)
	send("POST", root+"/reads", "viewer", workspaceJSON(t, map[string]any{
		"instance": "main", "view": "grants", "database_oid": 123, "database_name": "orders", "previous": request.ID,
	}), 201, nil)
	send("POST", root+"/claim?access=1", "agent", "", 200, &claim)
	if claim.Work == nil || claim.Work.After != "0000000050/0000000009/CONNECT" {
		t.Fatalf("wrong grant keyset cursor: %+v", claim.Work)
	}
	receipt(map[string]any{"databases": nil, "grants": grants[49:], "more": false}, 400)
	publish(3, false, false)
	send("GET", root+"/reads/"+request.ID, "viewer", "", 404, nil)
	receipt(map[string]any{"databases": nil, "grants": []any{}, "more": false}, 409)

	publish(4, true, false)
	send("POST", root+"/reads", "viewer", `{"instance":"main","view":"memberships"}`, 409, nil)
	publish(5, true, true)
	send("POST", root+"/reads", "viewer", `{"instance":"main","view":"effective","database_oid":123,"database_name":"orders"}`, 201, &request)
	claim.Work = nil
	send("POST", root+"/claim?access=1", "agent", "", 200, &claim)
	if claim.Work != nil {
		t.Fatal("first-version access connector claimed an effective privilege query")
	}
	send("POST", root+"/claim?access=2", "agent", "", 200, &claim)
	if claim.Work == nil || claim.Work.View != "effective" || claim.Work.ID != request.ID || claim.Work.DatabaseOID != 123 {
		t.Fatalf("missing effective privilege target: %+v", claim.Work)
	}
	receipt(map[string]any{"databases": nil, "memberships": []any{}, "more": false}, 400)
	effective := make([]map[string]any, 50)
	for i := range effective {
		privilege := map[string]bool{"allowed": true, "grant_option": false}
		effective[i] = map[string]any{"role_oid": i + 1, "role": fmt.Sprintf("member-%03d", i+1), "login": true,
			"connect": privilege, "create": privilege, "temporary": privilege}
	}
	receipt(map[string]any{"databases": nil, "effective": effective, "more": true}, 200)
	send("POST", root+"/reads", "viewer", workspaceJSON(t, map[string]any{
		"instance": "main", "view": "grants", "database_oid": 123, "database_name": "orders", "previous": request.ID,
	}), 409, nil)
	send("POST", root+"/reads", "viewer", workspaceJSON(t, map[string]any{
		"instance": "main", "view": "effective", "database_oid": 123, "database_name": "orders", "previous": request.ID,
	}), 201, nil)
	send("POST", root+"/claim?access=2", "agent", "", 200, &claim)
	if claim.Work == nil || claim.Work.After != "member-050" {
		t.Fatalf("incorrect effective privilege cursor: %+v", claim.Work)
	}
	publish(6, true, false)
	send("GET", root+"/reads/"+request.ID, "viewer", "", 404, nil)
	receipt(map[string]any{"databases": nil, "effective": []any{}, "more": false}, 409)
}
