SET LOCAL lock_timeout = '2s';

CREATE FUNCTION cmp_guard_redfish_subscription_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT cmp_operation_recovery_allows(clock_timestamp(),true) THEN
        RAISE EXCEPTION 'Redfish subscription dispatch is frozen' USING ERRCODE='PT409';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_redfish_subscription_dispatch_guard
    BEFORE INSERT OR UPDATE OF status ON cmp_redfish_event_subscriptions
    FOR EACH ROW WHEN (NEW.status IN ('creating','deleting'))
    EXECUTE FUNCTION cmp_guard_redfish_subscription_dispatch();

CREATE FUNCTION cmp_guard_redfish_subscription_transfer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM cmp_redfish_event_subscriptions
        WHERE (tenant_id,account_id)=(OLD.tenant_id,OLD.account_id) AND status<>'absent'
    ) THEN
        RAISE EXCEPTION 'Redfish subscription prevents account transfer' USING ERRCODE='PT409';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_redfish_subscription_transfer_guard
    BEFORE UPDATE OF project_id ON cmp_cloud_accounts
    FOR EACH ROW WHEN (OLD.provider='redfish' AND OLD.project_id IS DISTINCT FROM NEW.project_id)
    EXECUTE FUNCTION cmp_guard_redfish_subscription_transfer();
