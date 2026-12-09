SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_container_monitor_sources
    ADD COLUMN runtime text NOT NULL DEFAULT 'docker',
    ADD COLUMN runtime_namespace text NOT NULL DEFAULT '',
    ADD CONSTRAINT cmp_container_monitor_runtime CHECK (
        (runtime='docker' AND runtime_namespace='') OR
        (runtime='containerd' AND runtime_namespace<>'' AND colima<>'')
    );
