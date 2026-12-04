package cloudtest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func checkManualSubscriptionRecovery(t *testing.T, db *sql.DB, fixture *redfishSubscriptionFixture, account, api string,
	run func(string, string, string, ...string) (string, error), advanceCredentials func()) {
	t.Helper()
	const reviewer = "fixture-subscription-recovery-approver-token"
	const submit, approve = "request-recovery", "approve-recovery"
	execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
			VALUES ('lab','reviewer','service','fixture','subscription-reviewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('lab','compute','reviewer','approver')`)
	sum := sha256.Sum256([]byte(reviewer))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','reviewer',now()+interval '1 hour')`, sum[:])

	runStatus := func(action, actor, expected string, args ...string) string {
		t.Helper()
		out, err := run(action, api, actor, args...)
		var response struct{ Status, Revision string }
		if err != nil || json.Unmarshal([]byte(out), &response) != nil || response.Status != expected || response.Revision == "" {
			t.Fatalf("%s got %q, want %s: %v", action, out, expected, err)
		}
		return response.Revision
	}
	expectError := func(want error, action, actor string, args ...string) {
		t.Helper()
		if _, err := run(action, api, actor, args...); !errors.Is(err, want) {
			t.Fatalf("%s returned %v, want %v", action, err, want)
		}
	}
	unapplied := func(operation, phase string) string {
		t.Helper()
		fixture.mu.Lock()
		fixture.dropBeforeApply = true
		fixture.mu.Unlock()
		if _, err := run(operation, api, freshnessToken); !provider.IsFailure(err, provider.OutcomeUnknown) {
			t.Fatalf("%s did not record a lost response: %v", operation, err)
		}
		return runStatus("status", freshnessToken, phase)
	}
	ageDispatch := func() {
		t.Helper()
		execFreshness(t, db, `UPDATE cmp_redfish_event_subscriptions SET updated_at=statement_timestamp()-interval '2 minutes'
			WHERE (tenant_id,account_id)=('lab',$1)`, account)
	}

	deleting := unapplied("disable", "deleting")
	evidence := strings.Repeat("ab", 32)
	advanceCredentials()
	expectError(identity.ErrAccountConflict, submit, freshnessToken, deleting, evidence)
	ageDispatch()
	expectError(identity.ErrAccountConflict, approve, reviewer, deleting, evidence)
	expectError(identity.ErrForbidden, submit, reviewer, deleting, evidence)
	runStatus(submit, freshnessToken, "recovery_requested", deleting, evidence)
	runStatus(submit, freshnessToken, "recovery_requested", deleting, evidence)
	expectError(identity.ErrForbidden, approve, freshnessToken, deleting, evidence)
	expectError(identity.ErrAccountStale, approve, reviewer, deleting, strings.Repeat("cd", 32))
	fixture.mu.Lock()
	fixture.hide = true
	fixture.mu.Unlock()
	expectError(identity.ErrAccountConflict, approve, reviewer, deleting, evidence)
	fixture.mu.Lock()
	fixture.hide = false
	fixture.mu.Unlock()
	activeRevision := runStatus(approve, reviewer, "active", deleting, evidence)
	if replay := runStatus(approve, reviewer, "active", deleting, evidence); replay != activeRevision {
		t.Fatal("recovery replay advanced subscription revision")
	}
	runStatus("disable", freshnessToken, "absent")

	creating := unapplied("enable", "creating")
	ageDispatch()
	expectError(identity.ErrAccountConflict, submit, freshnessToken, creating, evidence)
	advanceCredentials()
	runStatus(submit, freshnessToken, "recovery_requested", creating, evidence)
	fixture.mu.Lock()
	fixture.present = true
	fixture.mu.Unlock()
	expectError(identity.ErrAccountConflict, approve, reviewer, creating, evidence)
	fixture.mu.Lock()
	fixture.present = false
	fixture.mu.Unlock()
	fixture.mu.Lock()
	fixture.present = true
	fixture.mu.Unlock()
	expectError(identity.ErrAccountConflict, approve, reviewer, creating, evidence)
	fixture.mu.Lock()
	fixture.present = false
	fixture.mu.Unlock()
	runStatus(approve, reviewer, "absent", creating, evidence)
	fixture.mu.Lock()
	calls := [2]int{fixture.posts, fixture.deletes}
	fixture.mu.Unlock()
	if calls != [2]int{4, 3} {
		t.Fatalf("manual recovery caused an additional BMC mutation: %v", calls)
	}
	runStatus("enable", freshnessToken, "active")
	var recoveryCount int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_redfish_subscription_recoveries
		WHERE (tenant_id,account_id,requested_by,reviewed_by)=('lab',$1,'viewer','reviewer') AND evidence_sha256=$2`, account, evidence).
		Scan(&recoveryCount); err != nil || recoveryCount != 2 {
		t.Fatalf("two-person recovery evidence was not preserved: %d %v", recoveryCount, err)
	}
	var audit string
	expectedAudit := strings.Join([]string{"requested/" + evidence, "settled/" + evidence, "requested/" + evidence, "settled/" + evidence}, ",")
	if err := db.QueryRowContext(t.Context(), `SELECT string_agg(outcome,',' ORDER BY revision ASC,occurred_at ASC)
		FROM cmp_project_audit WHERE (tenant_id,account_id,action)=('lab',$1,'redfish-event-subscription-recovery')`, account).
		Scan(&audit); err != nil || audit != expectedAudit {
		t.Fatalf("unexpected recovery audit trail: %v %v", audit, err)
	}
}
