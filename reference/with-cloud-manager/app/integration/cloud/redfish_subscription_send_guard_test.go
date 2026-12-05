package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
)

type redfishSubscriptionSendScenario struct {
	operation, change, phase string
	want                     error
}

func TestAcceptanceRedfishSubscriptionRejectsLateChanges(t *testing.T) {
	for _, scenario := range []redfishSubscriptionSendScenario{
		{"enable", "freeze", "absent", controller.ErrRedfishSubscriptionFrozen},
		{"enable", "event-grant", "absent", identity.ErrForbidden},
		{"enable", "schedule", "absent", identity.ErrAccountConflict},
		{"enable", "credential", "creating", identity.ErrAccountStale},
		{"disable", "freeze", "active", controller.ErrRedfishSubscriptionFrozen},
		{"disable", "revision", "deleting", identity.ErrAccountStale},
	} {
		t.Run(scenario.operation+"/"+scenario.change, func(t *testing.T) {
			checkRedfishEventSubscription(t, scenario)
		})
	}
}

func injectRedfishSubscriptionCommitChange(t *testing.T, db *sql.DB, change string) {
	t.Helper()
	pitrExec(t, db, `CREATE TABLE fixture_subscription_send_change(change text PRIMARY KEY)`)
	pitrExec(t, db, `INSERT INTO fixture_subscription_send_change VALUES ($1)`, change)
	pitrExec(t, db, `CREATE FUNCTION fixture_change_redfish_subscription_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
	DECLARE change_kind text;
	BEGIN
		DELETE FROM fixture_subscription_send_change RETURNING change INTO change_kind;
		CASE change_kind
		WHEN 'freeze' THEN
			UPDATE cmp_operation_recovery_fence SET frozen=true,generation=generation+1,cutoff_at=clock_timestamp() WHERE singleton;
		WHEN 'event-grant' THEN
			UPDATE cmp_inventory_event_sources SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,account_id,principal_id)=(NEW.tenant_id,NEW.project_id,NEW.account_id,'bmc-events');
		WHEN 'schedule' THEN
			UPDATE cmp_inventory_schedules SET enabled=false
			WHERE (tenant_id,account_id,region,kind)=(NEW.tenant_id,NEW.account_id,NEW.region,'bare-metal');
		WHEN 'credential' THEN
			UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
			WHERE (tenant_id,account_id)=(NEW.tenant_id,NEW.account_id);
		WHEN 'revision' THEN
			UPDATE cmp_redfish_event_subscriptions SET revision=revision+1
			WHERE (tenant_id,account_id)=(NEW.tenant_id,NEW.account_id);
		ELSE NULL;
		END CASE;
		RETURN NEW;
	END $$;
	CREATE TRIGGER fixture_redfish_subscription_dispatch_change AFTER INSERT ON cmp_project_audit
	FOR EACH ROW WHEN (NEW.action='redfish-event-subscription' AND NEW.outcome IN ('creating','deleting'))
	EXECUTE FUNCTION fixture_change_redfish_subscription_dispatch()`)
}
