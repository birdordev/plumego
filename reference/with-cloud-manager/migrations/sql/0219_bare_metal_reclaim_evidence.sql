LOCK TABLE cmp_bare_metal_reclaims IN SHARE ROW EXCLUSIVE MODE;

CREATE TABLE cmp_bare_metal_reclaim_evidence (
    tenant_id text NOT NULL REFERENCES cmp_tenants,
    evidence_sha256 text NOT NULL CHECK (evidence_sha256 ~ '^[0-9a-f]{64}$'),
    PRIMARY KEY (tenant_id,evidence_sha256)
);

INSERT INTO cmp_bare_metal_reclaim_evidence(tenant_id,evidence_sha256)
SELECT DISTINCT tenant_id,evidence_sha256 FROM cmp_bare_metal_reclaims
WHERE evidence_sha256 IS NOT NULL;

CREATE FUNCTION cmp_guard_bare_metal_reclaim_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF (OLD.tenant_id,OLD.evidence_sha256) IS NOT DISTINCT FROM (NEW.tenant_id,NEW.evidence_sha256) THEN
            RETURN NEW;
        END IF;
    END IF;
    INSERT INTO cmp_bare_metal_reclaim_evidence(tenant_id,evidence_sha256)
    VALUES (NEW.tenant_id,NEW.evidence_sha256) ON CONFLICT DO NOTHING;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'bare-metal reclaim evidence was already used' USING ERRCODE='PT409';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_bare_metal_reclaim_evidence_guard
    AFTER INSERT OR UPDATE OF tenant_id,evidence_sha256 ON cmp_bare_metal_reclaims
    FOR EACH ROW WHEN (NEW.evidence_sha256 IS NOT NULL)
    EXECUTE FUNCTION cmp_guard_bare_metal_reclaim_evidence();
