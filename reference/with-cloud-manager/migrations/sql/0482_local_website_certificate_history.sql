SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_website_certificate_history (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    source text NOT NULL,
    observed_at timestamptz NOT NULL,
    available boolean NOT NULL,
    minimum_hours integer NOT NULL CHECK (minimum_hours BETWEEN 1 AND 2160),
    gateway text NOT NULL,
    version text NOT NULL,
    sites jsonb NOT NULL CHECK (jsonb_typeof(sites)='array' AND jsonb_array_length(sites)<=24),
    PRIMARY KEY (tenant_id,project_id,connector_id,source,observed_at),
    FOREIGN KEY (tenant_id,project_id,connector_id,source) REFERENCES cmp_local_website_certificates ON DELETE CASCADE,
    CHECK (available OR (gateway='' AND version='' AND sites='[]'))
);

CREATE FUNCTION cmp_capture_website_certificate_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND NEW.available=OLD.available AND NEW.minimum_hours=OLD.minimum_hours
       AND NEW.gateway=OLD.gateway AND NEW.version=OLD.version
       AND NEW.sites @> OLD.sites AND OLD.sites @> NEW.sites THEN
        RETURN NEW;
    END IF;
    INSERT INTO cmp_local_website_certificate_history
        (tenant_id,project_id,connector_id,source,observed_at,available,minimum_hours,gateway,version,sites)
    VALUES (NEW.tenant_id,NEW.project_id,NEW.connector_id,NEW.source,NEW.last_attempt,NEW.available,NEW.minimum_hours,
        CASE WHEN NEW.available THEN NEW.gateway ELSE '' END,
        CASE WHEN NEW.available THEN NEW.version ELSE '' END,
        CASE WHEN NEW.available THEN NEW.sites ELSE '[]'::jsonb END);
    DELETE FROM cmp_local_website_certificate_history
        WHERE (tenant_id,project_id,connector_id,source)=(NEW.tenant_id,NEW.project_id,NEW.connector_id,NEW.source)
        AND observed_at <= (
            SELECT observed_at FROM cmp_local_website_certificate_history
            WHERE (tenant_id,project_id,connector_id,source)=(NEW.tenant_id,NEW.project_id,NEW.connector_id,NEW.source)
            ORDER BY observed_at DESC OFFSET 64 LIMIT 1
        );
    RETURN NEW;
END
$$;

CREATE TRIGGER cmp_website_certificate_change AFTER INSERT OR UPDATE OF sites,available,minimum_hours,gateway,version
    ON cmp_local_website_certificates FOR EACH ROW EXECUTE FUNCTION cmp_capture_website_certificate_change();

-- 迁移只保留最后一次真实上报。采集失败时不把旧站点状态标为新观测。
INSERT INTO cmp_local_website_certificate_history
    (tenant_id,project_id,connector_id,source,observed_at,available,minimum_hours,gateway,version,sites)
SELECT tenant_id,project_id,connector_id,source,last_attempt,available,minimum_hours,
    CASE WHEN available THEN gateway ELSE '' END,
    CASE WHEN available THEN version ELSE '' END,
    CASE WHEN available THEN sites ELSE '[]'::jsonb END
FROM cmp_local_website_certificates;
