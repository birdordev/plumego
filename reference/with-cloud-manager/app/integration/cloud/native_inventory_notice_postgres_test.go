package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type nativeNoticeFixture struct {
	account, cloud, region, remote, event string
}

func TestAcceptanceNativeInventoryNotices(t *testing.T) {
	db, app := prepareFreshnessReport(t)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('lab','native-relay','service','fixture','native-notices');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('lab','compute','native-relay','viewer')`)
	sum := sha256.Sum256([]byte(inventoryEventBridgeToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','native-relay',now()+interval '1 hour')`, sum[:])

	cases := []nativeNoticeFixture{
		{"native-tc", provider.TencentCVM, "ap-guangzhou", "100012345678", `{"id":"notification","source":"cvm.cloud.tencent",
			"region":"ap-guangzhou","subject":"ins-test","type":"cvm:ErrorEvent:PingUnreachable"}`},
		{"native-ali", provider.AlibabaECS, "cn-hangzhou", "1234567890987654", `{"id":"notification","source":"acs.ecs","specversion":"1.0",
			"type":"ecs:Instance:StateChange","aliyunaccountid":"1234567890987654",
			"subject":"acs.ecs:cn-hangzhou:1234567890987654:215672","aliyunregionid":"cn-shanghai"}`},
		{"native-hw", provider.HuaweiECS, "cn-north-4", "0123456789abcdef0123456789abcdef:fedcba9876543210fedcba9876543210",
			`{"cts":{"trace_id":"notification","domain_id":"0123456789abcdef0123456789abcdef",
			"project_id":"fedcba9876543210fedcba9876543210","service_type":"ECS","resource_type":"ecs",
			"trace_name":"startServer","code":202}}`},
	}
	for _, notice := range cases {
		execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
			VALUES ('lab',$1,'compute',$2,$3,'fixture/native-notices','read_only')`, notice.account, notice.cloud, notice.remote)
		execFreshness(t, db, `INSERT INTO cmp_inventory_schedules
			(tenant_id,account_id,region,kind,interval_seconds,next_at) VALUES ('lab',$1,$2,'instance',600,now()+interval '1 hour')`,
			notice.account, notice.region)
		t.Run(notice.account, func(t *testing.T) {
			verifyNativeInventoryNotice(t, app, notice)
		})
	}

	var recorded, due int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_inventory_event_receipts WHERE principal_id='native-relay' AND event_id LIKE 'native:%'),
		(SELECT count(*) FROM cmp_inventory_schedules WHERE tenant_id='lab' AND region IN ('ap-guangzhou','cn-hangzhou','cn-north-4')
			AND kind='instance' AND next_at<=statement_timestamp() AND config_revision=1 AND fence=0)`).Scan(&recorded, &due)
	if err != nil || recorded != len(cases) || due != len(cases) {
		t.Fatalf("unexpected receipt and schedule state: %d %d %v", recorded, due, err)
	}
	verifyNativeNoticeCLIAndContract(t, app, cases[0])
}

func verifyNativeInventoryNotice(t *testing.T, handler http.Handler, notice nativeNoticeFixture) {
	t.Helper()
	base := inventoryEventRoot(notice.account)
	path := base + "/inventory-events/native"
	body := encodeNativeNotice(t, notice)
	scheduleResponse(t, handler, "POST", path, "", "", body, 401)
	scheduleResponse(t, handler, "POST", path, inventoryEventBridgeToken, "", body, 403)
	scheduleResponse(t, handler, "PUT", base+"/inventory-event-sources/native-relay", freshnessToken, `"0"`, `{"active":true}`, 200)
	scheduleResponse(t, handler, "POST", path, inventoryEventBridgeToken, "", strings.Replace(body, notice.remote, "wrong-owner", 1), 403)
	duplicateField := strings.Replace(body, `"event":{`, `"event":{"id":"repeat","id":"other",`, 1)
	scheduleResponse(t, handler, "POST", path, inventoryEventBridgeToken, "", duplicateField, 400)
	scheduleResponse(t, handler, "POST", path, inventoryEventBridgeToken, "", body+strings.Repeat(" ", 128<<10), 413)
	first := postInventoryEvent(t, handler, path, body)
	replay := postInventoryEvent(t, handler, path, body)
	if first.Duplicate || first.ScheduleID == "" || !replay.Duplicate ||
		first.ScheduleID != replay.ScheduleID || !first.AcceptedAt.Equal(replay.AcceptedAt) {
		t.Fatalf("native receipt did not deduplicate: %+v / %+v", first, replay)
	}
}

func verifyNativeNoticeCLIAndContract(t *testing.T, handler http.Handler, notice nativeNoticeFixture) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunCloudAccountsClient(t.Context(), []string{"inventory-event-submit-native", "lab", "compute", notice.account},
		server.URL, inventoryEventBridgeToken, strings.NewReader(encodeNativeNotice(t, notice)), &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"duplicate":true`) {
		t.Fatalf("native event CLI: %v %s", err, output.String())
	}
	response := freshnessRequest(t, handler, "/openapi.json", "")
	var document openapi.Document
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	post := document.Paths["/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/native"].Post
	if post == nil || post.RequestBody == nil || len(post.Security) != 1 || post.OperationID != "submitNativeInventoryEvent" {
		t.Fatalf("invalid OpenAPI native notification operation: %+v", post)
	}
	if _, present := post.Security[0]["serviceBearer"]; !present {
		t.Fatalf("native notification should only accept a service credential: %+v", post.Security)
	}
}

func encodeNativeNotice(t *testing.T, f nativeNoticeFixture) string {
	t.Helper()
	payload, err := json.Marshal(publiccloud.InventoryNotice{RemoteIdentity: f.remote, Region: f.region, Event: json.RawMessage(f.event)})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}
