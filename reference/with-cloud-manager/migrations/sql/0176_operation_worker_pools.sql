SET LOCAL lock_timeout = '2s';

CREATE VIEW cmp_operation_worker_pools AS
SELECT operation_id AS task_id,
    CASE WHEN resource_kind='instance' AND action IN ('start','stop','reboot')
        THEN 'short' ELSE 'long' END AS pool
FROM cmp_instance_operations;

CREATE VIEW cmp_operation_short_tasks AS
SELECT task_id FROM cmp_operation_worker_pools WHERE pool='short';

CREATE VIEW cmp_operation_long_tasks AS
SELECT task_id FROM cmp_operation_worker_pools WHERE pool='long';
