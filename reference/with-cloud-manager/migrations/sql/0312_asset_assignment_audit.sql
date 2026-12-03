SET LOCAL lock_timeout = '2s';

CREATE FUNCTION cmp_audit_asset_assignment() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    departed_project text;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF (NEW.state,NEW.project_id,NEW.assignment_source,NEW.remote_project)
            IS NOT DISTINCT FROM (OLD.state,OLD.project_id,OLD.assignment_source,OLD.remote_project) THEN
            RETURN NEW;
        END IF;
        IF OLD.state = 'mapped' AND OLD.project_id IS DISTINCT FROM NEW.project_id THEN
            departed_project := OLD.project_id;
        END IF;
    ELSIF NEW.state = 'inherited' THEN
        RETURN NEW;
    END IF;

    INSERT INTO cmp_project_audit
        (tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,outcome,revision,occurred_at)
    SELECT s.tenant_id,p.project_id,'ownership','reconcile_asset_assignment',NEW.external_id,s.kind,s.account_id,s.region,
           CASE WHEN p.project_id <> a.project_id AND p.project_id = departed_project THEN 'assignment_ended'
                WHEN NEW.state = 'inherited' THEN 'assignment_account'
                WHEN NEW.state = 'conflict' OR (NEW.project_id <> a.project_id AND proposed.project_id IS NULL) THEN 'assignment_pending'
                ELSE 'assignment_' || NEW.assignment_source END,
           COALESCE(policy.revision,0),statement_timestamp()
    FROM cmp_inventory_scopes AS s
    JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
    LEFT JOIN cmp_asset_tag_rule_sets AS policy USING (tenant_id,account_id)
    LEFT JOIN cmp_cloud_account_grants AS proposed
        ON (proposed.tenant_id,proposed.account_id,proposed.project_id)=(s.tenant_id,s.account_id,NEW.project_id)
    CROSS JOIN LATERAL (
        SELECT a.project_id
        UNION
        SELECT g.project_id FROM cmp_cloud_account_grants AS g
        WHERE (g.tenant_id,g.account_id)=(s.tenant_id,s.account_id)
          AND g.project_id IN (NEW.project_id,departed_project)
    ) AS p
    WHERE (s.tenant_id,s.scope_id)=(NEW.tenant_id,NEW.scope_id)
      AND s.kind NOT IN ('security-group-rule','snapshot')
      AND NOT EXISTS (SELECT 1 FROM cmp_asset_ownership AS own
          WHERE (own.scope_id,own.external_id)=(s.scope_id,NEW.external_id));

    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_audit_asset_assignment_capture AFTER INSERT OR UPDATE ON cmp_asset_tag_assignments
    FOR EACH ROW EXECUTE FUNCTION cmp_audit_asset_assignment();
