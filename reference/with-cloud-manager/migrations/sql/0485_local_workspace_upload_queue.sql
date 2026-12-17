SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_uploads
    ADD COLUMN queued boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT cmp_workspace_upload_queued_empty
        CHECK (NOT queued OR (NOT submitted AND next_offset=0));
