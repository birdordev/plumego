ALTER TABLE cmp_billing_pull_batches
    ADD COLUMN profile_retained boolean NOT NULL DEFAULT false,
    ADD COLUMN profile_raw bytea CHECK (octet_length(profile_raw) BETWEEN 1 AND 131072),
    ADD CONSTRAINT cmp_billing_pull_profile_retained CHECK (profile_retained=(profile_raw IS NOT NULL));
