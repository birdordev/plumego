SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operation_events ADD COLUMN dispatch_worker_revision text;
ALTER TABLE cmp_instance_operation_events ADD CONSTRAINT cmp_operation_event_dispatch_revision_check
    CHECK (dispatch_worker_revision IS NULL OR
        (status='applying' AND dispatch_worker_revision ~ '^([0-9a-f]{40}|[0-9a-f]{64})$')) NOT VALID;

ALTER TABLE cmp_instance_launches ADD COLUMN replay_worker_revision text;
ALTER TABLE cmp_instance_launches ADD CONSTRAINT cmp_instance_launch_replay_revision_check
    CHECK (replay_worker_revision IS NULL OR
        (replayed_at IS NOT NULL AND replay_worker_revision ~ '^([0-9a-f]{40}|[0-9a-f]{64})$')) NOT VALID;
