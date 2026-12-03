SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_kvm_vms
    ADD COLUMN restart_generation bigint NOT NULL DEFAULT 0,
    DROP CONSTRAINT cmp_kvm_vms_state_check,
    DROP CONSTRAINT cmp_kvm_vms_shutdown_request_check,
    DROP CONSTRAINT cmp_kvm_vms_shutdown_review_check,
    ADD CONSTRAINT cmp_kvm_vms_state_check CHECK (state IN
        ('awaiting_approval','rejected','queued','staging','staged','defining','defined','starting','running',
         'shutdown_requested','shutdown_queued','stopping','stopped','start_requested','start_queued','powering_on',
         'retire_requested','retire_queued','undefining','retired',
         'restart_requested','restart_queued','restart_stopping','restart_start_queued','restart_starting')) NOT VALID,
    ADD CONSTRAINT cmp_kvm_vms_shutdown_request_check CHECK (
        CASE WHEN state IN ('shutdown_requested','shutdown_queued','stopping','stopped',
                            'start_requested','start_queued','powering_on','retire_requested','retire_queued','undefining','retired',
                            'restart_requested','restart_queued','restart_stopping','restart_start_queued','restart_starting')
             THEN shutdown_requester_id<>'' AND shutdown_requester_revision>0
             ELSE shutdown_requester_id='' AND shutdown_requester_revision=0 END) NOT VALID,
    ADD CONSTRAINT cmp_kvm_vms_shutdown_review_check CHECK (
        CASE WHEN state IN ('shutdown_queued','stopping','stopped',
                            'start_requested','start_queued','powering_on','retire_requested','retire_queued','undefining','retired',
                            'restart_queued','restart_stopping','restart_start_queued','restart_starting')
             THEN shutdown_reviewer_id<>'' AND shutdown_reviewer_revision>0 AND shutdown_reviewer_id<>shutdown_requester_id
             ELSE shutdown_reviewer_id='' AND shutdown_reviewer_revision=0 END) NOT VALID,
    ADD CONSTRAINT cmp_kvm_vms_restart_generation_check CHECK (
        CASE WHEN state IN ('restart_requested','restart_queued','restart_stopping','restart_start_queued','restart_starting')
             THEN restart_generation>0 ELSE restart_generation=0 END) NOT VALID;

ALTER TABLE cmp_kvm_events DROP CONSTRAINT cmp_kvm_events_action_check,
    ADD CONSTRAINT cmp_kvm_events_action_check CHECK (action IN
        ('register','drain','resume','rebind','reserve','release','vm_submit','vm_approve','vm_reject',
         'vm_stage','vm_staged','vm_define','vm_defined','vm_start','vm_running','vm_shutdown_request','vm_shutdown_approve',
         'vm_shutdown_reject','vm_shutdown','vm_stopped','vm_retire_request','vm_retire_approve',
         'vm_retire_reject','vm_undefine','vm_retired','vm_start_request','vm_start_approve','vm_start_reject','vm_power_on',
         'vm_cold_handoff','vm_live_migrated','vm_recovered','vm_restart_request','vm_restart_approve','vm_restart_reject',
         'vm_restart_shutdown','vm_restart_stopped','vm_restart_stop_only','vm_restart_start','vm_restart_complete')) NOT VALID;

ALTER TABLE cmp_kvm_fenced_vm_recoveries DROP CONSTRAINT cmp_kvm_fenced_vm_recoveries_source_state_check,
    ADD CONSTRAINT cmp_kvm_fenced_vm_recoveries_source_state_check CHECK
        (source_state IN ('staging','staged','defining','defined','starting','stopping','powering_on','undefining',
                          'restart_stopping','restart_starting')) NOT VALID;
