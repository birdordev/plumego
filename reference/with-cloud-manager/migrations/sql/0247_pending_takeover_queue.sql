CREATE INDEX cmp_asset_management_takeover_queue ON cmp_asset_management_takeovers
    (tenant_id,project_id,expires_at,request_id) WHERE status='pending';
