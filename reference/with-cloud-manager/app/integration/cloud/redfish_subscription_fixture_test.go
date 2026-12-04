package cloudtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
)

func setSubscriptionRecoveryFence(ctx context.Context, db *sql.DB, frozen bool) error {
	_, err := db.ExecContext(ctx, `UPDATE cmp_operation_recovery_fence
		SET frozen=$1, generation=generation+CASE WHEN $1 THEN 1 ELSE 0 END,
		    cutoff_at=CASE WHEN $1 THEN clock_timestamp() ELSE cutoff_at END
		WHERE singleton`, frozen)
	return err
}

func checkAccountTransferSubscription(t *testing.T, db *sql.DB, blocked func()) {
	t.Helper()
	for _, phase := range []string{"creating", "active", "deleting"} {
		member := eventSubscriptionMember
		if phase == "creating" {
			member = ""
		}
		pitrExec(t, db, `INSERT INTO cmp_redfish_event_subscriptions
			(tenant_id,account_id,project_id,remote_identity,destination_sha256,status,member_path,revision)
			SELECT tenant_id,account_id,project_id,remote_identity,repeat('0',64),$1,$2,1 FROM cmp_cloud_accounts
			WHERE (tenant_id,account_id)=('tenant','bmc')
			ON CONFLICT (tenant_id,account_id) DO UPDATE SET status=$1,member_path=$2,revision=cmp_redfish_event_subscriptions.revision+1`,
			phase, member)
		blocked()
	}
	pitrExec(t, db, `UPDATE cmp_redfish_event_subscriptions SET status='absent',member_path='',revision=revision+1
		WHERE (tenant_id,account_id)=('tenant','bmc')`)
}

const eventServicePath = "/redfish/v1/EventService"
const eventCollectionPath = eventServicePath + "/Subscriptions"
const eventSubscriptionMember = eventCollectionPath + "/managed"
const subscriptionETag = `"version-1"`

type redfishSubscriptionFixture struct {
	mu                               sync.Mutex
	posts, deletes                   int
	present, hide, weak              bool
	dropPost, dropDelete, rejectPost bool
	dropBeforeApply                  bool
	destination, source, eventBearer string
	password                         string
}

func (f *redfishSubscriptionFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/redfish/v1/" {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials were sent before Redfish identity verification")
		}
		writeSubscriptionFixture(t, w, map[string]any{"UUID": powerBMC,
			"Systems":      map[string]string{"@odata.id": "/redfish/v1/Systems"},
			"EventService": map[string]string{"@odata.id": eventServicePath}})
		return
	}
	if user, password, ok := r.BasicAuth(); !ok || user != "subscription-admin" || password != f.password {
		t.Error("incorrect BMC credentials")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/redfish/v1/Systems":
		writeSubscriptionFixture(t, w, map[string]any{"Members@odata.count": 0, "Members": []string{}})
	case r.Method == http.MethodGet && r.URL.Path == eventServicePath:
		writeSubscriptionFixture(t, w, map[string]any{"@odata.id": eventServicePath, "ServiceEnabled": true,
			"Subscriptions": map[string]string{"@odata.id": eventCollectionPath}})
	case r.Method == http.MethodGet && r.URL.Path == eventCollectionPath:
		members := make([]map[string]string, 0, 1)
		if f.present && !f.hide {
			members = append(members, map[string]string{"@odata.id": eventSubscriptionMember})
		}
		writeSubscriptionFixture(t, w, map[string]any{"Members@odata.count": len(members), "Members": members})
	case r.Method == http.MethodGet && r.URL.Path == eventSubscriptionMember:
		if !f.present || f.hide {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		etag := subscriptionETag
		if f.weak {
			etag = "W/" + etag
		}
		w.Header().Set("ETag", etag)
		writeSubscriptionFixture(t, w, map[string]any{"@odata.id": eventSubscriptionMember, "Destination": f.destination,
			"Context": f.source, "Protocol": "Redfish", "EventFormatType": "Event", "VerifyCertificate": true,
			"HttpHeaders": []map[string]string{{"Authorization": f.eventBearer}}})
	case r.Method == http.MethodPost && r.URL.Path == eventCollectionPath:
		f.posts++
		if f.dropBeforeApply {
			f.dropBeforeApply = false
			dropSubscriptionFixtureResponse(t, w)
			return
		}
		if f.rejectPost {
			f.rejectPost = false
			w.WriteHeader(400)
			return
		}
		var input struct {
			Destination       string
			Context           string
			Protocol          string
			EventFormatType   string
			VerifyCertificate bool
			HttpHeaders       []map[string]string
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || f.present || input.Protocol != "Redfish" || input.EventFormatType != "Event" ||
			!input.VerifyCertificate || len(input.HttpHeaders) != 1 || input.HttpHeaders[0]["Authorization"] != "Bearer "+inventoryEventBridgeToken {
			t.Error("incorrect or repeated BMC subscription creation")
			w.WriteHeader(400)
			return
		}
		f.present, f.destination, f.source, f.eventBearer = true, input.Destination, input.Context, input.HttpHeaders[0]["Authorization"]
		if f.dropPost {
			f.dropPost = false
			dropSubscriptionFixtureResponse(t, w)
			return
		}
		w.Header().Set("Location", eventSubscriptionMember)
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete && r.URL.Path == eventSubscriptionMember:
		f.deletes++
		if !f.present || f.weak || r.Header.Get("If-Match") != subscriptionETag {
			t.Error("BMC subscription deletion lacked a current strong ETag")
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if f.dropBeforeApply {
			f.dropBeforeApply = false
			dropSubscriptionFixtureResponse(t, w)
			return
		}
		f.present = false
		if f.dropDelete {
			f.dropDelete = false
			dropSubscriptionFixtureResponse(t, w)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		t.Error("unexpected BMC subscription request")
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeSubscriptionFixture(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func dropSubscriptionFixtureResponse(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}
