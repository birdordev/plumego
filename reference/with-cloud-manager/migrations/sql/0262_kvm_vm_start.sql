ALTER TABLE cmp_kvm_vms
    ADD COLUMN start_requester_id text NOT NULL DEFAULT '',
    ADD COLUMN start_requester_revision bigint NOT NULL DEFAULT 0,
    ADD COLUMN start_reviewer_id text NOT NULL DEFAULT '',
    ADD COLUMN start_reviewer_revision bigint NOT NULL DEFAULT 0,
    DROP CONSTRAINT cmp_kvm_vms_state_check,
    DROP CONSTRAINT cmp_kvm_vms_shutdown_request_check,
    DROP CONSTRAINT cmp_kvm_vms_shutdown_review_check,
    ADD CONSTRAINT cmp_kvm_vms_state_check CHECK (state IN
        ('awaiting_approval','rejected','queued','staging','staged','defining','defined','starting','running',
         'shutdown_requested','shutdown_queued','stopping','stopped','start_requested','start_queued','powering_on',
         'retire_requested','retire_queued','undefining','retired')),
    ADD CONSTRAINT cmp_kvm_vms_shutdown_request_check CHECK (
        CASE WHEN state IN ('shutdown_requested','shutdown_queued','stopping','stopped',
                            'start_requested','start_queued','powering_on','retire_requested','retire_queued','undefining','retired')
             THEN shutdown_requester_id<>'' AND shutdown_requester_revision>0
             ELSE shutdown_requester_id='' AND shutdown_requester_revision=0 END),
    ADD CONSTRAINT cmp_kvm_vms_shutdown_review_check CHECK (
        CASE WHEN state IN ('shutdown_queued','stopping','stopped',
                            'start_requested','start_queued','powering_on','retire_requested','retire_queued','undefining','retired')
             THEN shutdown_reviewer_id<>'' AND shutdown_reviewer_revision>0 AND shutdown_reviewer_id<>shutdown_requester_id
             ELSE shutdown_reviewer_id='' AND shutdown_reviewer_revision=0 END),
    ADD CONSTRAINT cmp_kvm_vms_start_request_check CHECK (
        CASE WHEN state IN ('start_requested','start_queued','powering_on')
             THEN start_requester_id<>'' AND start_requester_revision>0
             ELSE start_requester_id='' AND start_requester_revision=0 END),
    ADD CONSTRAINT cmp_kvm_vms_start_review_check CHECK (
        CASE WHEN state IN ('start_queued','powering_on')
             THEN start_reviewer_id<>'' AND start_reviewer_revision>0 AND start_reviewer_id<>start_requester_id
             ELSE start_reviewer_id='' AND start_reviewer_revision=0 END);

ALTER TABLE cmp_kvm_events DROP CONSTRAINT cmp_kvm_events_action_check,
    ADD CONSTRAINT cmp_kvm_events_action_check CHECK (action IN
        ('register','drain','resume','rebind','reserve','release','vm_submit','vm_approve','vm_reject',
         'vm_stage','vm_staged','vm_define','vm_defined','vm_start','vm_running','vm_shutdown_request','vm_shutdown_approve',
         'vm_shutdown_reject','vm_shutdown','vm_stopped','vm_retire_request','vm_retire_approve',
         'vm_retire_reject','vm_undefine','vm_retired','vm_start_request','vm_start_approve','vm_start_reject','vm_power_on'));

ALTER TABLE cmp_kvm_fenced_vm_recoveries DROP CONSTRAINT cmp_kvm_fenced_vm_recoveries_source_state_check,
    ADD CONSTRAINT cmp_kvm_fenced_vm_recoveries_source_state_check CHECK
        (source_state IN ('staging','staged','defining','defined','starting','stopping','powering_on','undefining'));
