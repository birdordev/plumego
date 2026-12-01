ALTER TABLE cmp_kvm_events
    ADD COLUMN vm_id uuid REFERENCES cmp_kvm_vms,
    ADD COLUMN vm_revision bigint,
    ADD COLUMN vm_state text,
    ADD COLUMN vm_observation text,
    DROP CONSTRAINT cmp_kvm_events_action_check,
    ADD CONSTRAINT cmp_kvm_events_action_check CHECK (action IN
        ('register','drain','resume','rebind','reserve','release','vm_submit','vm_approve','vm_reject',
         'vm_stage','vm_staged','vm_define','vm_defined','vm_start','vm_running','vm_shutdown_request','vm_shutdown_approve',
         'vm_shutdown_reject','vm_shutdown','vm_stopped','vm_retire_request','vm_retire_approve',
         'vm_retire_reject','vm_undefine','vm_retired','vm_start_request','vm_start_approve','vm_start_reject','vm_power_on',
         'vm_cold_handoff','vm_live_migrated','vm_recovered')),
    ADD CONSTRAINT cmp_kvm_events_vm_snapshot_check CHECK (
        CASE WHEN vm_id IS NULL THEN vm_revision IS NULL AND vm_state IS NULL AND vm_observation IS NULL
        ELSE action LIKE 'vm\_%' AND placement_id IS NOT NULL AND vm_revision IS NOT NULL AND vm_revision>0
            AND vm_state IS NOT NULL AND vm_state<>'' AND vm_observation IS NOT NULL END);

CREATE UNIQUE INDEX cmp_kvm_events_vm_revision ON cmp_kvm_events (vm_id, vm_revision DESC) WHERE vm_id IS NOT NULL;
