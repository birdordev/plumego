SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_firewall_scan_watermarks
    ADD COLUMN source_tags jsonb NOT NULL DEFAULT '[]',
    ADD CONSTRAINT cmp_local_firewall_scan_source_tags_bound CHECK (
        jsonb_typeof(source_tags) = 'array' AND jsonb_array_length(source_tags) <= 16
    ) NOT VALID;

CREATE INDEX cmp_local_firewall_scan_source_tags_recent
    ON cmp_local_firewall_scan_watermarks (tenant_id,project_id,observed_through DESC)
    WHERE source_tags <> '[]'::jsonb;
