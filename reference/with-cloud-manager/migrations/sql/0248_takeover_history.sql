ALTER TABLE cmp_asset_management_takeovers
    ADD COLUMN asset_name text NOT NULL DEFAULT '',
    ADD COLUMN account_id text NOT NULL DEFAULT '',
    ADD COLUMN region text NOT NULL DEFAULT '',
    ADD COLUMN resource_kind text NOT NULL DEFAULT '';

CREATE INDEX cmp_asset_management_takeover_history ON cmp_asset_management_takeovers
    (tenant_id,project_id,created_at DESC,request_id DESC);
