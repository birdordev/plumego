package apitest

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceComposeProjectHistoryScope(t *testing.T) {
	t.Parallel()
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
	for _, connector := range []string{"site", "other"} {
		agent := "agent"
		if connector == "other" {
			agent = "agent2"
		}
		send("POST", diagnosticsConnectorList, "admin", fmt.Sprintf(`{"id":%q,"agent":%q}`, connector, agent), 201, nil)
	}
	engine, otherEngine := strings.Repeat("c", 64), strings.Repeat("d", 64)
	// Keep every timestamp equal to exercise the ID tiebreaker. The two connectors intentionally reuse an operation ID.
	diagnosticExec(t, db, `WITH entries AS (
		SELECT 'site' AS connector, 'deploy-'||lpad(i::text,3,'0') AS id, 'catalog-site' AS target, 'podman' AS runtime,
			$1::text AS engine, 'compose' AS kind FROM generate_series(1,55) AS fixture(i)
		UNION ALL SELECT 'other','deploy-006','catalog-site','podman',$1,'compose'
		UNION ALL SELECT 'site','wrong-engine','catalog-site','podman',$2,'compose'
		UNION ALL SELECT 'site','wrong-runtime','catalog-site','docker',$1,'compose'
		UNION ALL SELECT 'site','wrong-application','catalog-site-copy','podman',$1,'compose'
		UNION ALL SELECT 'site','wrong-kind','catalog-site','podman',$1,'site-systemd'
		UNION ALL SELECT 'site','legacy','catalog-site','podman',NULL,'compose'
	)
	INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status,created_at)
	SELECT 'tenant','project',connector,id,jsonb_build_object('kind',kind,'target',target,'version','v1',
		'manifest',CASE WHEN engine IS NOT NULL THEN jsonb_build_object(
			'target',jsonb_build_object('runtime',runtime),'resolved',jsonb_build_object('engine_sha256',engine))::text ELSE '' END),
		'admin','requested',statement_timestamp() FROM entries`, engine, otherEngine)

	route := diagnosticsSite + "/compose-projects/catalog-site/operations?runtime=podman&engine_sha256=" + engine
	var first, second localruntime.OperationPage
	send("GET", route, "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Items[0].ID != "deploy-055" || first.Next == "" {
		t.Fatalf("unexpected first page length %d, cursor %t", len(first.Items), first.Next != "")
	}
	cursor := "&before=" + url.QueryEscape(first.Next)
	send("GET", route+cursor, "viewer", "", 200, &second)
	if len(second.Items) != 5 || second.Items[0].ID != "deploy-005" || second.Items[4].ID != "deploy-001" || second.Next != "" {
		t.Fatalf("unexpected second page: %+v", second)
	}
	for from, to := range map[string]string{
		"/local-connectors/site/": "/local-connectors/other/", "catalog-site": "catalog-site-copy",
		"runtime=podman": "runtime=docker", engine: otherEngine,
	} {
		send("GET", strings.Replace(route, from, to, 1)+cursor, "viewer", "", 400, nil)
	}
	send("GET", route+"&runtime=docker", "viewer", "", 400, nil)
	send("GET", route+"&before=deploy-001", "viewer", "", 400, nil)
	send("GET", strings.Replace(route, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	send("GET", route, "", "", 401, nil)
}
