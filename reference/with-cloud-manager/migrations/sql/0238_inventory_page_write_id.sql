SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_scopes ADD COLUMN last_page_write_id text;
