package apitest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

const smsFixtureKey = "fixture-sms-credential-key"
const smsFixtureID = "fixture-sms-key"
const smsFixturePhone = "+12025550123"

func TestAcceptanceTencentSMSAlertDelivery(t *testing.T) {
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
	const project = "/v1/tenants/tenant/projects/project"
	const failures = project + "/alert-delivery-failures"
	const first = "00000000-0000-4000-8000-000000ab1234"
	const uncertain = "00000000-0000-4000-8000-000000ef1234"
	const interrupted = "00000000-0000-4000-8000-000000ab9999"
	var requests, opening atomic.Int32
	const requestID = "0b000000-0000-4000-8000-000000000001"
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		raw, err := io.ReadAll(io.LimitReader(r.Body, 8192))
		var body struct {
			PhoneNumberSet, TemplateParamSet        []string
			SmsSdkAppId, TemplateId, SessionContext string
		}
		if err != nil || r.Host != "sms.tencentcloudapi.com" || r.Method != "POST" || r.URL.RequestURI() != "/" ||
			r.Header.Get("X-TC-Action") != "SendSms" || r.Header.Get("X-TC-Version") != "2021-01-11" ||
			r.Header.Get("X-TC-Region") != "ap-guangzhou" || !validSMSFixtureSignature(r, raw) ||
			json.Unmarshal(raw, &body) != nil || strings.Join(body.PhoneNumberSet, "") != smsFixturePhone ||
			len(body.PhoneNumberSet) != 1 || len(body.TemplateParamSet) != 1 || body.SmsSdkAppId != "1400000000" ||
			len(body.SessionContext) != 36 || bytes.Contains(raw, []byte("failure-subject")) {
			t.Error("unexpected signed SMS request")
			w.WriteHeader(400)
			return
		}
		ref := body.TemplateParamSet[0]
		switch {
		case ref == "ab1234" && body.TemplateId == "10" && opening.Add(1) == 1:
			if err := json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{
				"RequestId": requestID, "Error": map[string]string{"Code": "RequestLimitExceeded"},
			}}); err != nil {
				t.Error(err)
			}
			return
		case ref == "ab1234" && (body.TemplateId == "10" || body.TemplateId == "11"):
		case ref == "ef1234" && body.TemplateId == "10":
			body.SessionContext = requestID
		default:
			t.Error("wrong SMS template or duplicate dispatch after interrupted receipt")
			w.WriteHeader(400)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{
			"RequestId": requestID, "SendStatusSet": []map[string]string{{
				"Code": "Ok", "SerialNo": "sms-ticket", "PhoneNumber": smsFixturePhone, "SessionContext": body.SessionContext,
			}},
		}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(fixture.Close)
	client := fixture.Client()
	transport := client.Transport.(*http.Transport)
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "sms.tencentcloudapi.com:443" {
			return nil, errors.New("unexpected destination")
		}
		return (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
	}
	transport.TLSClientConfig.ServerName = fixture.Certificate().DNSNames[0]
	cfg := delivery.Config{ID: "sms-oncall", Tenant: "tenant", Project: "project", IncludeAlerts: true, AlertGroup: "on-call",
		TencentSMS: &delivery.TencentSMSConfig{SecretID: smsFixtureID, SecretKey: smsFixtureKey, Region: "ap-guangzhou",
			SDKAppID: "1400000000", PhoneNumber: smsFixturePhone, OpenedTemplateID: "10", ResolvedTemplateID: "11"}}
	send("PUT", project+"/alert-notification-groups/on-call", "admin",
		`{"after":0,"enabled":true,"rules":["scan_failures"]}`, 200, nil)
	destination, err := delivery.NewDestination(cfg)
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	publisher, err := delivery.NewPublisher(t.Context(), store, []delivery.Destination{destination}, client)
	if err != nil {
		t.Fatal(err)
	}
	stopCtx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(stopCtx, delivery.PublisherLive) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	const insert = `INSERT INTO cmp_project_alerts(alert_id,tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ($1::uuid,'tenant','project','scan_failures','failure-subject-'||$1::uuid::text,'instance','','','failure')`
	diagnosticExec(t, db, insert, first)
	waitDelivery := func(id, event, status string) {
		t.Helper()
		awaitLiveConnectorWorkflow(t, "SMS "+status, func() bool {
			var current string
			err := db.QueryRowContext(t.Context(), `SELECT CASE WHEN delivered_at IS NOT NULL THEN 'accepted'
				WHEN failed_at IS NOT NULL THEN failure WHEN failure IS NOT NULL THEN failure ELSE 'pending' END
				FROM cmp_operation_event_outbox WHERE alert_id=$1 AND sink_id='sms-oncall' AND event_type=$2`, id, event).Scan(&current)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			return current == status
		})
	}
	waitDelivery(first, "project.alert.opened", "rate_limited")
	diagnosticExec(t, db, `UPDATE cmp_operation_event_outbox SET available_at=statement_timestamp() WHERE alert_id=$1`, first)
	waitDelivery(first, "project.alert.opened", "accepted")
	diagnosticExec(t, db, `UPDATE cmp_project_alerts SET resolved_at=clock_timestamp(),resolution_reason='aligned',revision=revision+1 WHERE alert_id=$1`, first)
	waitDelivery(first, "project.alert.resolved", "accepted")
	diagnosticExec(t, db, insert, uncertain)
	waitDelivery(uncertain, "project.alert.opened", "sms_unconfirmed")
	if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), insert, interrupted); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO cmp_sms_dispatch_guards(sink_id,event_id,lease_token)
			SELECT sink_id,public_id,'interrupted-worker' FROM cmp_operation_event_outbox WHERE alert_id=$1`, interrupted)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	waitDelivery(interrupted, "project.alert.opened", "sms_unconfirmed")
	var listed alerts.AlertDeliveryPage
	body := send("GET", failures, "admin", "", 200, &listed)
	if requests.Load() != 4 || len(listed.Items) != 2 || strings.Contains(body, smsFixturePhone) || strings.Contains(body, smsFixtureKey) {
		t.Fatal("unexpected SMS retries, failure results or private fields")
	}
	for _, item := range listed.Items {
		if item.Channel != "tencent_sms" || item.Reason != "sms_unconfirmed" || item.RetryAvailable {
			t.Fatalf("incorrect unconfirmed alert attempt: %+v", item)
		}
		if err := store.Retry(t.Context(), destination, item.ID); !errors.Is(err, delivery.ErrNotFailed) {
			t.Fatalf("CLI retry accepted ambiguous SMS: %v", err)
		}
		send("POST", failures+"/"+item.Sink+"/"+item.ID+"/retry", "admin",
			workspaceJSON(t, map[string]time.Time{"failed_at": item.FailedAt}), 409, nil)
	}
	var page alerts.Page
	send("GET", project+"/alerts?status=all&ref=ab1234", "viewer", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].ID != first {
		t.Fatalf("alert reference did not locate the expected alert: %+v", page)
	}
	send("GET", project+"/alerts?ref=nothex", "viewer", "", 400, nil)
}

func validSMSFixtureSignature(r *http.Request, raw []byte) bool {
	stamped := r.Header.Get("X-TC-Timestamp")
	unix, err := strconv.ParseInt(stamped, 10, 64)
	if err != nil || time.Since(time.Unix(unix, 0)).Abs() > time.Minute || r.Header.Get("Content-Type") != "application/json; charset=utf-8" {
		return false
	}
	date := time.Unix(unix, 0).UTC().Format("2006-01-02")
	mac := func(key []byte, value string) []byte {
		hash := hmac.New(sha256.New, key)
		_, _ = io.WriteString(hash, value)
		return hash.Sum(nil)
	}
	scope := date + "/sms/tc3_request"
	hash := sha256.Sum256(raw)
	canonical := "POST\n/\n\ncontent-type:application/json; charset=utf-8\nhost:" + r.Host + "\n\ncontent-type;host\n" + hex.EncodeToString(hash[:])
	canonicalHash := sha256.Sum256([]byte(canonical))
	signature := mac(mac(mac(mac([]byte("TC3"+smsFixtureKey), date), "sms"), "tc3_request"),
		"TC3-HMAC-SHA256\n"+stamped+"\n"+scope+"\n"+hex.EncodeToString(canonicalHash[:]))
	expected := "TC3-HMAC-SHA256 Credential=" + smsFixtureID + "/" + scope + ", SignedHeaders=content-type;host, Signature=" + hex.EncodeToString(signature)
	return hmac.Equal([]byte(r.Header.Get("Authorization")), []byte(expected))
}
