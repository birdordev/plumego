SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_kvm_hosts
    ADD COLUMN boot_observation_sha256 text CHECK (boot_observation_sha256 ~ '^[0-9a-f]{64}$'),
    ADD COLUMN boot_observation_revision bigint CHECK (boot_observation_revision>0),
    ADD COLUMN boot_observation_sequence bigint CHECK (boot_observation_sequence>0),
    ADD CONSTRAINT cmp_kvm_boot_observation_complete CHECK (
        num_nonnulls(boot_observation_sha256,boot_observation_revision,boot_observation_sequence) IN (0,3));

ALTER TABLE cmp_kvm_host_maintenance_windows
    ADD COLUMN require_reboot boolean NOT NULL DEFAULT false,
    ADD COLUMN start_boot_id_sha256 text CHECK (start_boot_id_sha256 ~ '^[0-9a-f]{64}$'),
    ADD COLUMN reboot_armed_at timestamptz CHECK (reboot_armed_at>started_at),
    ADD COLUMN armed_boot_id_sha256 text CHECK (armed_boot_id_sha256 ~ '^[0-9a-f]{64}$'),
    ADD COLUMN finish_boot_id_sha256 text CHECK (finish_boot_id_sha256 ~ '^[0-9a-f]{64}$'),
    ADD CONSTRAINT cmp_kvm_maintenance_reboot_armed CHECK (
        (reboot_armed_at IS NULL)=(armed_boot_id_sha256 IS NULL) AND (require_reboot OR reboot_armed_at IS NULL)),
    ADD CONSTRAINT cmp_kvm_maintenance_reboot_observed CHECK (
        NOT require_reboot OR (
            start_boot_id_sha256 IS NOT NULL AND (
                finished_at IS NULL OR (
                    reboot_armed_at IS NOT NULL AND finish_empty_inventory_at>reboot_armed_at AND
                    finish_boot_id_sha256 IS NOT NULL AND finish_boot_id_sha256<>start_boot_id_sha256
                    AND finish_boot_id_sha256<>armed_boot_id_sha256
                )
            )
        )
    ),
    ADD CONSTRAINT cmp_kvm_maintenance_boot_finish CHECK (finished_at IS NOT NULL OR finish_boot_id_sha256 IS NULL);
