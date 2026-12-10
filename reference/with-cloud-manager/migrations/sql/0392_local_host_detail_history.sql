SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_host_samples ADD COLUMN details jsonb;
