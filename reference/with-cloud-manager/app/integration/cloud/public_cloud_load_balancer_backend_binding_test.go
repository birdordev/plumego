package cloudtest

import (
	"database/sql"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func backendMemberRead(r *http.Request) bool {
	return r.Header.Get("X-TC-Action") == "DescribeTargetGroupInstances" ||
		r.Header.Get("X-ACS-Action") == "ListServerGroupServers" ||
		r.Header.Get("X-ACS-Action") == "DescribeVServerGroupAttribute" ||
		r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members")
}

func backendBindingFault(t *testing.T, db *sql.DB, table string, fault *commitReplyFault, transport http.RoundTripper) (http.RoundTripper, func(), func(string)) {
	t.Helper()
	pitrExec(t, db, `CREATE SEQUENCE fixture_backend_binding_conflict;
		CREATE FUNCTION fixture_fail_backend_binding() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.binding_key='' AND NEW.binding_key<>'' AND NOT (SELECT is_called FROM fixture_backend_binding_conflict)
				AND EXISTS (SELECT 1 FROM cmp_instance_operations WHERE operation_id=NEW.operation_id AND status='queued') THEN
				PERFORM nextval('fixture_backend_binding_conflict');
				RAISE EXCEPTION 'fixture backend binding serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_fail_backend_binding BEFORE UPDATE OF binding_key ON `+table+`
			FOR EACH ROW EXECUTE FUNCTION fixture_fail_backend_binding();`)
	var ready atomic.Bool
	workerTransport := pitrPowerTransport(func(r *http.Request) (*http.Response, error) {
		response, err := transport.RoundTrip(r)
		if err == nil && backendMemberRead(r) && ready.CompareAndSwap(true, false) {
			fault.armed.Store(true)
		}
		return response, err
	})
	return workerTransport, func() { ready.Store(true) }, func(id string) {
		t.Helper()
		var conflict bool
		var attempts int
		err := db.QueryRowContext(t.Context(), `SELECT (SELECT is_called FROM fixture_backend_binding_conflict),attempts
			FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&conflict, &attempts)
		lostReply := fault.replyLost.Swap(false)
		if err != nil || !conflict || !lostReply || attempts != 1 || ready.Load() {
			t.Fatalf("backend binding recovery: conflict=%t lost_reply=%t attempts=%d error=%v", conflict, lostReply, attempts, err)
		}
	}
}
