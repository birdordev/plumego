CREATE FUNCTION cmp_guard_redfish_account_transfer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.remote_identity IS NULL AND NEW.remote_identity IS NULL THEN
        RETURN NEW;
    END IF;

    IF OLD.mode NOT IN ('read_only','write_enabled') OR NOT EXISTS (
        SELECT 1 FROM cmp_inventory_scopes AS s
        JOIN cmp_bare_metal_scan_proofs AS proof ON (proof.scope_id,proof.generation)=(s.scope_id,s.generation)
        WHERE (s.tenant_id,s.account_id,s.kind,s.region)=(OLD.tenant_id,OLD.account_id,'bare-metal',split_part(OLD.remote_identity,':',3))
          AND NOT s.running AND s.credential_revision=OLD.credential_revision
          AND s.completed_credential_revision=OLD.credential_revision AND proof.completed_at=s.completed_at
          AND proof.completed_at>statement_timestamp()-interval '10 minutes'
    ) OR EXISTS (
        SELECT 1 FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING(scope_id)
        LEFT JOIN cmp_asset_ownership AS own ON (own.scope_id,own.external_id)=(o.scope_id,o.external_id)
        WHERE (s.tenant_id,s.account_id,s.kind)=(OLD.tenant_id,OLD.account_id,'bare-metal')
          AND own.project_id IS DISTINCT FROM NEW.project_id
    ) OR EXISTS (
        SELECT 1 FROM cmp_bare_metal_reclaims
        WHERE (tenant_id,account_id)=(OLD.tenant_id,OLD.account_id) AND state IN ('requested','approved','claimed','verified')
    ) OR EXISTS (
        SELECT 1 FROM cmp_instance_operations
        WHERE (tenant_id,account_id,resource_kind)=(OLD.tenant_id,OLD.account_id,'bare-metal')
          AND status IN ('awaiting_approval','queued','applying','observing','needs_review')
    ) OR EXISTS (
        SELECT 1 FROM cmp_bare_metal_deployments AS d JOIN cmp_instance_operations AS b ON b.operation_id=d.boot_operation
        WHERE (d.tenant_id,d.account_id)=(OLD.tenant_id,OLD.account_id)
          AND d.result IS NULL AND d.expires_at>statement_timestamp() AND b.status<>'failed'
    ) THEN
        RAISE EXCEPTION 'Redfish account custody prevents transfer' USING ERRCODE='PT409';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_redfish_account_transfer_guard
    BEFORE UPDATE OF project_id ON cmp_cloud_accounts
    FOR EACH ROW WHEN (OLD.provider='redfish' AND OLD.project_id IS DISTINCT FROM NEW.project_id)
    EXECUTE FUNCTION cmp_guard_redfish_account_transfer();
