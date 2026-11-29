CREATE TABLE cmp_archived_admission_confirmations (
    source_id text NOT NULL,
    operation_id text NOT NULL,
    confirmed_at timestamptz,
    PRIMARY KEY (source_id,operation_id),
    FOREIGN KEY (source_id,operation_id) REFERENCES cmp_archived_admissions (source_id,operation_id)
);
