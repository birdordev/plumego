SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_objects ADD COLUMN bare_metal_offline_interrupted_at timestamptz;

UPDATE cmp_inventory_objects AS o
SET bare_metal_offline_interrupted_at=statement_timestamp()
FROM cmp_inventory_scopes AS s
WHERE s.scope_id=o.scope_id AND s.kind='bare-metal'
  AND (o.status<>'off' OR o.missing_generation IS NOT NULL OR o.removed_at IS NOT NULL);
