SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_workload_scale_intents
    DROP CONSTRAINT cmp_workload_scale_intents_check,
    ADD CONSTRAINT cmp_workload_scale_intents_replicas_check
        CHECK (replicas BETWEEN 0 AND 100 AND replicas<>current_replicas);
