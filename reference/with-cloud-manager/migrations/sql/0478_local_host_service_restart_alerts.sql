SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_host_detail_threshold_rules
    DROP CONSTRAINT cmp_local_host_detail_threshold_rules_metric_check,
    DROP CONSTRAINT cmp_local_host_detail_threshold_rules_threshold_check,
    ADD CONSTRAINT cmp_local_host_detail_threshold_rules_metric_check CHECK (
        metric IN ('disk_io_bps','disk_busy_bp','network_drops_ps','network_errors_ps','inode_bp','swap_bp','service_restart_increase')) NOT VALID,
    ADD CONSTRAINT cmp_local_host_detail_threshold_rules_threshold_check CHECK (
        threshold > 0 AND threshold <= CASE
            WHEN metric IN ('inode_bp','swap_bp','disk_busy_bp') THEN 10000
            WHEN metric='service_restart_increase' THEN 4294967295
            ELSE 9007199254740991 END) NOT VALID;

ALTER TABLE cmp_project_alerts
    DROP CONSTRAINT cmp_project_alert_linux_host_detail_scope,
    ADD CONSTRAINT cmp_project_alert_linux_host_detail_scope CHECK (
        rule <> 'linux_host_detail_threshold' OR (asset_id IS NULL AND resource_kind='linux-host'
            AND source_status IN ('disk_io_bps','disk_busy_bp','network_drops_ps','network_errors_ps','inode_bp','swap_bp','service_restart_increase'))) NOT VALID;
