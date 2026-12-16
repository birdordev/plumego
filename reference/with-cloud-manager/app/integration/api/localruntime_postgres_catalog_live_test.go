//go:build linux || darwin

package apitest

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLivePostgresCatalogConnector(t *testing.T) {
	bin := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN")
	socket := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET")
	systemID := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID")
	if bin == "" || socket == "" || systemID == "" {
		t.Skip("requires an isolated PostgreSQL catalog with inventory_owner")
	}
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
	server := httptest.NewTLSServer(api)
	defer server.Close()

	dir := t.TempDir()
	token, config := filepath.Join(dir, "token"), filepath.Join(dir, "connector.json")
	source := map[string]string{"name": "main", "psql": filepath.Join(bin, "psql"), "socket_directory": socket, "system_identifier": systemID}
	for path, body := range map[string]string{
		token:  actors["agent"],
		config: workspaceJSON(t, map[string]any{"token_file": token, "postgres_instances": []map[string]string{source}}),
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	watch, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(watch, []string{"watch", "tenant", "project", "site", config},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	wait := func(what string, ready func() bool) {
		t.Helper()
		for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if ready() {
				return
			}
		}
		t.Fatalf("did not observe %s", what)
	}
	wait("fresh PostgreSQL snapshot", func() bool {
		var snapshot localruntime.Snapshot
		send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
		return len(snapshot.Resources) == 1 && snapshot.Resources[0].PostgresInventory != nil &&
			snapshot.Resources[0].PostgresInventory.Status == "observed"
	})
	base := diagnosticsSite + "/postgres-catalog/reads"
	type completed struct {
		Status string
		Page   *struct {
			Databases   []localruntime.PostgresDatabase
			Roles       []struct{ Name string }
			Memberships []struct {
				Role, Member, Grantor string
				Admin                 bool  `json:"admin_option"`
				Inherit               *bool `json:"inherit_option"`
				Set                   *bool `json:"set_option"`
			}
			Effective []struct {
				Role                       string
				Login                      bool
				Connect, Create, Temporary struct {
					Allowed     bool
					GrantOption bool `json:"grant_option"`
				}
			}
			Grants []struct {
				GranteeOID  uint32 `json:"grantee_oid"`
				Grantee     string
				Grantor     string
				Privilege   string
				GrantOption bool `json:"grant_option"`
			}
		}
	}
	read := func(input map[string]any, want string) completed {
		t.Helper()
		input["instance"] = "main"
		var job struct{ ID string }
		send("POST", base, "viewer", workspaceJSON(t, input), 201, &job)
		var current completed
		wait("connector catalog result", func() bool {
			wire := send("GET", base+"/"+job.ID, "viewer", "", 200, &current)
			if current.Status == "pending" || current.Status == "claimed" {
				return false
			}
			if current.Status != want || strings.Contains(wire, socket) || strings.Contains(wire, systemID) ||
				strings.Contains(wire, "rolpassword") || strings.Contains(wire, "rolconfig") {
				t.Fatalf("unexpected catalog result: %s", wire)
			}
			return true
		})
		return current
	}
	found := read(map[string]any{"filter": "INVENTORY_OWNER"}, "ready")
	if found.Page == nil || len(found.Page.Databases) != 1 || found.Page.Databases[0].Name != "aa_orders" {
		t.Fatalf("unexpected database catalog: %+v", found)
	}
	database := found.Page.Databases[0]
	roles := read(map[string]any{"view": "roles", "filter": "INVENTORY_OWNER"}, "ready")
	if roles.Page == nil || len(roles.Page.Roles) != 1 || roles.Page.Roles[0].Name != "inventory_owner" {
		t.Fatalf("unexpected projected role catalog: %+v", roles)
	}
	grants := read(map[string]any{"view": "grants", "database_oid": database.OID, "database_name": database.Name}, "ready")
	if grants.Page == nil {
		t.Fatal("missing database grants")
	}
	var public, owner bool
	for _, grant := range grants.Page.Grants {
		if grant.Privilege == "CONNECT" && grant.Grantor == "inventory_owner" {
			public = public || grant.GranteeOID == 0 && grant.Grantee == ""
			owner = owner || grant.Grantee == "inventory_owner"
		}
	}
	if !public || !owner {
		t.Fatalf("missing default PUBLIC or owner grants: %+v", grants.Page.Grants)
	}
	if os.Getenv("PLUMEGO_POSTGRES_GRANT_OPTION_FIXTURE") == "1" {
		explicit := read(map[string]any{"view": "grants", "database_oid": database.OID, "database_name": database.Name, "filter": "access_user"}, "ready")
		if explicit.Page == nil || len(explicit.Page.Grants) != 1 || explicit.Page.Grants[0].Grantee != "access_user" ||
			explicit.Page.Grants[0].Grantor != "inventory_owner" || !explicit.Page.Grants[0].GrantOption {
			t.Fatalf("missing explicit grant option: %+v", explicit)
		}
	}
	read(map[string]any{"view": "grants", "database_oid": database.OID, "database_name": "wrong_database"}, "unavailable")
	if os.Getenv("PLUMEGO_POSTGRES_ACCESS_DETAILS_FIXTURE") == "1" {
		memberships := read(map[string]any{"view": "memberships", "filter": "access_group"}, "ready")
		if memberships.Page == nil || len(memberships.Page.Memberships) != 2 {
			t.Fatalf("unexpected direct members: %+v", memberships)
		}
		for _, edge := range memberships.Page.Memberships {
			if edge.Role != "access_group" || edge.Grantor != "inventory_admin" || edge.Inherit == nil || edge.Set == nil {
				t.Fatalf("incomplete membership options: %+v", edge)
			}
			switch edge.Member {
			case "inherited_user":
				if !edge.Admin || !*edge.Inherit || *edge.Set {
					t.Fatalf("unexpected inherited membership: %+v", edge)
				}
			case "set_only_user":
				if edge.Admin || *edge.Inherit || !*edge.Set {
					t.Fatalf("unexpected SET-only membership: %+v", edge)
				}
			default:
				t.Fatalf("unexpected member: %+v", edge)
			}
		}
		for _, role := range []string{"inherited_user", "set_only_user"} {
			effective := read(map[string]any{"view": "effective", "database_oid": database.OID, "database_name": database.Name, "filter": role}, "ready")
			if effective.Page == nil || len(effective.Page.Effective) != 1 {
				t.Fatalf("unexpected effective access for %s: %+v", role, effective)
			}
			row := effective.Page.Effective[0]
			inherits := role == "inherited_user"
			if row.Role != role || !row.Login || !row.Connect.Allowed || row.Connect.GrantOption ||
				row.Create.Allowed != inherits || row.Create.GrantOption != inherits || !row.Temporary.Allowed {
				t.Fatalf("unexpected PostgreSQL privilege evaluation: %+v", row)
			}
		}
		read(map[string]any{"view": "effective", "database_oid": database.OID, "database_name": "renamed"}, "unavailable")
	}
}
