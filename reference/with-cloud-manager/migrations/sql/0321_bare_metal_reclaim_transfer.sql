SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_bare_metal_reclaims
    ADD COLUMN consumed_ownership_revision bigint,
    ADD CONSTRAINT cmp_reclaim_consumed_ownership_revision CHECK (
        consumed_ownership_revision IS NULL OR
        (state='consumed' AND consumed_ownership_revision=ownership_revision+1)
    ),
    ADD CONSTRAINT cmp_reclaim_consumed_ownership_event
        FOREIGN KEY (scope_id,system_id,consumed_ownership_revision)
        REFERENCES cmp_asset_ownership_events (scope_id,external_id,revision);
