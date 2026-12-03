SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_kvm_host_maintenance_windows (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    site_id text NOT NULL,
    host_id text NOT NULL,
    maintenance_id text NOT NULL CHECK (maintenance_id ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$'),
    started_by text NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    started_revision bigint NOT NULL CHECK (started_revision>0),
    started_generation bigint NOT NULL CHECK (started_generation>0),
    start_empty_inventory_at timestamptz NOT NULL CHECK (start_empty_inventory_at<=started_at),
    finished_by text,
    finished_at timestamptz,
    finished_revision bigint,
    finished_generation bigint,
    finish_empty_inventory_at timestamptz,
    PRIMARY KEY (tenant_id,project_id,site_id,host_id,maintenance_id),
    FOREIGN KEY (tenant_id,project_id,site_id,host_id) REFERENCES cmp_kvm_hosts,
    FOREIGN KEY (tenant_id,project_id,started_by) REFERENCES cmp_memberships,
    FOREIGN KEY (tenant_id,project_id,finished_by) REFERENCES cmp_memberships,
    CHECK (num_nonnulls(finished_by,finished_at,finished_revision,finished_generation,finish_empty_inventory_at) IN (0,5)),
    CHECK (finished_revision>started_revision AND finished_generation>=started_generation AND
           finish_empty_inventory_at>started_at AND finished_at>=finish_empty_inventory_at)
);

CREATE UNIQUE INDEX cmp_kvm_host_active_maintenance ON cmp_kvm_host_maintenance_windows
    (tenant_id,project_id,site_id,host_id) WHERE finished_at IS NULL;

CREATE FUNCTION cmp_kvm_guard_host_maintenance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM cmp_kvm_host_maintenance_windows AS w
       WHERE (w.tenant_id,w.project_id,w.site_id,w.host_id)=(NEW.tenant_id,NEW.project_id,NEW.site_id,NEW.host_id)
         AND w.finished_at IS NULL) THEN
        RAISE check_violation USING CONSTRAINT = 'cmp_kvm_host_active_maintenance';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_kvm_host_maintenance_no_resume BEFORE UPDATE OF draining ON cmp_kvm_hosts
    FOR EACH ROW WHEN (OLD.draining AND NOT NEW.draining)
    EXECUTE FUNCTION cmp_kvm_guard_host_maintenance();

CREATE FUNCTION cmp_kvm_guard_maintenance_volume_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM cmp_kvm_hosts AS h
      WHERE (h.tenant_id,h.project_id,h.site_id,h.host_id)=(NEW.tenant_id,NEW.project_id,NEW.site_id,NEW.host_id)
      FOR SHARE;
    IF EXISTS (SELECT 1 FROM cmp_kvm_host_maintenance_windows AS w
       WHERE (w.tenant_id,w.project_id,w.site_id,w.host_id)=(NEW.tenant_id,NEW.project_id,NEW.site_id,NEW.host_id)
         AND w.finished_at IS NULL) THEN
        RAISE check_violation USING CONSTRAINT = 'cmp_kvm_host_active_maintenance';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_kvm_host_maintenance_no_volume_cleanup BEFORE INSERT ON cmp_kvm_volume_cleanups
    FOR EACH ROW EXECUTE FUNCTION cmp_kvm_guard_maintenance_volume_cleanup();
