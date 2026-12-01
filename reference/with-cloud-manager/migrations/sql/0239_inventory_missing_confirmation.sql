SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_objects ADD COLUMN last_missing_confirmation_id text;
