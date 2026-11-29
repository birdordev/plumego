ALTER TABLE cmp_archived_admission_confirmations
    ADD COLUMN standby_verified_at timestamptz,
    ADD CONSTRAINT cmp_archived_admission_standby_receipt_verified
        CHECK (standby_verified_at IS NULL OR
            (confirmed_at IS NOT NULL AND standby_verified_at >= confirmed_at)) NOT VALID;
