SET LOCAL lock_timeout = '2s';

CREATE FUNCTION cmp_launch_network_allowed(tenant text, account text, region_name text, subnet text, security_group text)
RETURNS boolean LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM cmp_cloud_accounts AS a WHERE (a.tenant_id,a.account_id)=(tenant,account)
        AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')) THEN
        RETURN true;
    END IF;

    PERFORM o.scope_id FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
    WHERE (s.tenant_id,s.account_id,s.region)=(tenant,account,region_name)
      AND ((s.kind='subnet' AND o.external_id=subnet) OR (s.kind='security-group' AND o.external_id=security_group))
    ORDER BY s.kind FOR SHARE OF o;

    RETURN NOT EXISTS (SELECT FROM cmp_inventory_scopes AS s JOIN cmp_asset_management_modes AS m USING (scope_id)
        WHERE (s.tenant_id,s.account_id,s.region)=(tenant,account,region_name)
          AND ((s.kind='subnet' AND m.external_id=subnet) OR (s.kind='security-group' AND m.external_id=security_group))
          AND m.mode IN ('external','observe'));
END $$;

CREATE FUNCTION cmp_guard_launch_network_write() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    denied boolean;
BEGIN
    IF TG_TABLE_NAME='cmp_instance_catalog_versions' THEN
        denied := NOT cmp_launch_network_allowed(NEW.tenant_id,NEW.account_id,NEW.region,NEW.network_id,NEW.security_group_id);
    ELSIF TG_TABLE_NAME='cmp_instance_launches' THEN
        SELECT NOT cmp_launch_network_allowed(op.tenant_id,op.account_id,op.region,NEW.network_id,NEW.security_group_id)
        INTO denied FROM cmp_instance_operations AS op WHERE op.operation_id=NEW.operation_id;
    ELSE
        SELECT NOT cmp_launch_network_allowed(NEW.tenant_id,NEW.account_id,NEW.region,launch.network_id,launch.security_group_id)
        INTO denied FROM cmp_instance_launches AS launch WHERE launch.operation_id=NEW.operation_id;
        IF denied AND NEW.status='applying' THEN
            RETURN NULL;
        END IF;
    END IF;

    IF denied THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='cmp_guard_launch_network_write',
            MESSAGE='instance creation requires writable network dependencies';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER cmp_guard_launch_network_transition BEFORE UPDATE OF status ON cmp_instance_operations FOR EACH ROW
    WHEN (NEW.action='create' AND ((OLD.status='awaiting_approval' AND NEW.status='queued') OR
        (OLD.status='queued' AND NEW.status='applying')))
    EXECUTE FUNCTION cmp_guard_launch_network_write();

CREATE TRIGGER cmp_guard_launch_network_admission BEFORE INSERT ON cmp_instance_launches FOR EACH ROW
    EXECUTE FUNCTION cmp_guard_launch_network_write();

CREATE TRIGGER cmp_guard_launch_network_catalog BEFORE INSERT ON cmp_instance_catalog_versions FOR EACH ROW
    EXECUTE FUNCTION cmp_guard_launch_network_write();

CREATE FUNCTION cmp_guard_launch_network_policy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND OLD.mode=NEW.mode THEN
        RETURN NEW;
    END IF;

    PERFORM o.scope_id FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
    JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
    WHERE s.scope_id=NEW.scope_id AND o.external_id=NEW.external_id
      AND s.kind IN ('subnet','security-group') AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')
    FOR UPDATE OF o;

    IF FOUND AND EXISTS (SELECT FROM cmp_inventory_scopes AS s JOIN cmp_instance_operations AS op USING (tenant_id,account_id,region)
        JOIN cmp_instance_launches AS launch USING (operation_id)
        WHERE s.scope_id=NEW.scope_id AND op.action='create'
          AND op.status IN ('awaiting_approval','queued','applying','observing','needs_review')
          AND ((s.kind='subnet' AND launch.network_id=NEW.external_id) OR
              (s.kind='security-group' AND launch.security_group_id=NEW.external_id))) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='cmp_guard_launch_network_policy',
            MESSAGE='unsettled instance creation binds the network management policy';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER cmp_guard_launch_network_policy BEFORE INSERT OR UPDATE OF mode ON cmp_asset_management_modes FOR EACH ROW
    EXECUTE FUNCTION cmp_guard_launch_network_policy();
