SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_uploads
    DROP CONSTRAINT cmp_local_workspace_uploads_next_offset_check,
    ADD CONSTRAINT cmp_local_workspace_uploads_next_offset_check
    CHECK (next_offset BETWEEN 0 AND 268435456);

ALTER TABLE cmp_local_workspace_upload_parts
    DROP CONSTRAINT cmp_local_workspace_upload_parts_byte_offset_check,
    ADD CONSTRAINT cmp_local_workspace_upload_parts_byte_offset_check
    CHECK (byte_offset BETWEEN 0 AND 268435455 AND byte_offset % 131072 = 0);
