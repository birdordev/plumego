CREATE TABLE cmp_archived_admissions (
    source_id text NOT NULL,
    operation_id text NOT NULL,
    delivery_id uuid NOT NULL,
    accepted_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    body_hash bytea NOT NULL CHECK (octet_length(body_hash)=32),
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 8192),
    PRIMARY KEY (source_id,operation_id),
    UNIQUE (source_id,delivery_id)
);

CREATE INDEX cmp_archived_admissions_window ON cmp_archived_admissions (source_id,accepted_at,operation_id COLLATE "C");
