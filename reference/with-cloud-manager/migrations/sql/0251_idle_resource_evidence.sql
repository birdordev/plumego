SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_objects ADD COLUMN idle_candidate_at timestamptz;

CREATE INDEX cmp_inventory_idle_candidates ON cmp_inventory_objects (scope_id,external_id)
    WHERE idle_candidate_at IS NOT NULL AND removed_at IS NULL;
