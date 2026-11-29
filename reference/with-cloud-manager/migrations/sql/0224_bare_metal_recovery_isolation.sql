SET LOCAL lock_timeout = '2s';

LOCK TABLE cmp_bare_metal_reclaims, cmp_bare_metal_reclaim_recoveries IN SHARE ROW EXCLUSIVE MODE;

INSERT INTO cmp_bare_metal_reclaim_evidence(tenant_id,evidence_sha256)
SELECT DISTINCT tenant_id,isolation_sha256 FROM cmp_bare_metal_reclaim_recoveries
WHERE state='verified'
ON CONFLICT DO NOTHING;

CREATE FUNCTION cmp_reserve_bare_metal_reclaim_artifact(artifact_tenant text, artifact_digest text) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    -- Recovery approval records both evidence pieces within one transaction. Per-tenant
    -- serialized registration avoids deadlocks from digest interleaving.
    PERFORM pg_advisory_xact_lock(hashtextextended('cmp-bare-metal-reclaim-artifact:'||artifact_tenant,0));
    INSERT INTO cmp_bare_metal_reclaim_evidence(tenant_id,evidence_sha256)
    VALUES (artifact_tenant,artifact_digest) ON CONFLICT DO NOTHING;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'bare-metal reclaim evidence was already used' USING ERRCODE='PT409';
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_guard_bare_metal_reclaim_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF (OLD.tenant_id,OLD.evidence_sha256) IS NOT DISTINCT FROM (NEW.tenant_id,NEW.evidence_sha256) THEN
            RETURN NEW;
        END IF;
    END IF;
    PERFORM cmp_reserve_bare_metal_reclaim_artifact(NEW.tenant_id,NEW.evidence_sha256);
    RETURN NEW;
END;
$$;

CREATE FUNCTION cmp_guard_bare_metal_recovery_isolation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF OLD.state='verified' AND
            (OLD.tenant_id,OLD.isolation_sha256) IS NOT DISTINCT FROM (NEW.tenant_id,NEW.isolation_sha256) THEN
            RETURN NEW;
        END IF;
    END IF;
    PERFORM cmp_reserve_bare_metal_reclaim_artifact(NEW.tenant_id,NEW.isolation_sha256);
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_bare_metal_recovery_isolation_guard
    AFTER INSERT OR UPDATE OF state,tenant_id,isolation_sha256 ON cmp_bare_metal_reclaim_recoveries
    FOR EACH ROW WHEN (NEW.state='verified')
    EXECUTE FUNCTION cmp_guard_bare_metal_recovery_isolation();
