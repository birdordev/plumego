import { translate } from '@/shared/i18n/runtime'

export function operationOutcomeLabel(reason?: string) {
  switch (reason) {
    case 'canceled_before_dispatch': return translate('ui.operation_withdrawn_before_dispatch')
    case 'cache_backup_observed': return translate('ui.cache_backup_completed')
    case 'cache_recovery_observed': return translate('ui.cache_recovery_ready')
    case 'cache_recovery_requires_evidence': return translate('ui.cache_recovery_review')
    case 'cache_backup_requires_evidence': return translate('ui.cache_backup_needs_evidence')
    case 'cache_backup_receipt_missing': return translate('ui.cache_backup_receipt_missing')
    case 'database_backup_receipt_missing': return translate('ui.database_manual_backup_receipt_missing')
    case 'bucket_versioning_retention_protected': return translate('ui.bucket_versioning_retention_protected')
    case 'bucket_versioning_replication_protected': return translate('ui.bucket_versioning_replication_protected')
    case 'instance_type_observed_from_audit': return translate('operations.instanceResize.auditConfirmed')
    case 'cache_backup_preconditions_unconfirmed': return translate('ui.cache_backup_preconditions')
    case 'cache_backup_disabled': return translate('ui.cache_backup_write_disabled')
    case 'cache_backup_failed': return translate('ui.cache_backup_native_failed')
    case 'cache_backup_preflight_unavailable': return translate('ui.cache_backup_preflight_unavailable')
    case 'approval_expired': return translate('ui.operation_approval_expired')
    case 'workload_scale_managed_by_hpa': return translate('ui.workload_scale_managed_by_hpa')
    case 'workload_scale_zero_disabled': return translate('kubernetes.scale.zero_disabled')
    case 'workload_scale_volume_retention_unsafe': return translate('kubernetes.scale.volume_retention_unsafe')
    case 'node_scheduling_observed': return translate('kubernetes.nodes.scheduling_observed')
    case 'node_scheduling_rejected':
    case 'node_scheduling_preconditions_unconfirmed': return translate('kubernetes.nodes.scheduling_preconditions')
    case 'node_scheduling_disabled':
    case 'node_scheduling_preflight_unavailable': return translate('kubernetes.nodes.scheduling_unavailable')
    case 'node_scheduling_requires_evidence': return translate('kubernetes.nodes.scheduling_review')
    case 'cronjob_suspension_observed': return translate('kubernetes.cronjobs.suspension_observed')
    case 'cronjob_suspension_rejected':
    case 'cronjob_suspension_preconditions_unconfirmed': return translate('kubernetes.cronjobs.suspension_stale')
    case 'cronjob_suspension_requires_evidence': return translate('kubernetes.cronjobs.suspension_review')
    case 'node_drain_observed': return translate('kubernetes.drain.observed')
    case 'node_drain_plan_changed': return translate('kubernetes.drain.plan_changed')
    case 'node_drain_eviction_wait_exhausted':
    case 'node_drain_dispatch_blocked':
    case 'node_drain_pod_still_present':
    case 'node_drain_node_still_occupied':
    case 'node_drain_read_unavailable': return translate('kubernetes.drain.review')
    default: return undefined
  }
}

export const actions: Readonly<Partial<Record<string, string>>> = {
  'recover-cache-instance': translate('ui.cache_recovery_title'),
  start: translate('ui.start'),
  stop: translate('ui.stop'),
  reboot: translate('ui.restart'),
  'power-on-bare-metal': translate('ui.naked_metal_on'),
  'shutdown-bare-metal': translate('ui.naked_metal_is_elegantly_off'),
  'stage-bare-metal-pxe': translate('ui.configure_one_time_pxe_startup'),
  'cancel-bare-metal-pxe': translate('ui.cancel_one_time_pxe_start'),
  delete: translate('ui.delete'),
  create: translate('ui.create_instance'),
  'create-network': translate('ui.create_network'),
  'retire-instance': translate('ui.decommissioned_cvm'),
  'create-volume': translate('ui.create_clouds'),
  'release-volume': translate('ui.release_the_clouds'),
  'enable-bucket-public-access-block': translate('ui.request_enable_bucket_public_access_block'),
  'enable-bucket-encryption': translate('ui.enable_the_default_encryption_of_the_object_barrel'),
  'set-bucket-versioning': translate('ui.control_changes_to_object_barrel_version'),
  'resize-instance': translate('ui.instance_specification_changes'),
  'resize-volume': translate('ui.the_clouds_are_expanding'),
  'rename-database-instance': translate('ui.host_database_change_of_name'),
  'recover-database-instance': translate('ui.host_database_restored_to_new_instance'),
  'create-database-backup': translate('ui.database_manual_backup'),
  'create-cache-backup': translate('ui.cache_backup_submit_title'),
  'rename-cache-instance': translate('ui.host_cache_change_name'),
  'rename-load-balancer': translate('ui.load_balance_change_name'),
  'create-dns-record': translate('ui.add_public_network_dns_records'),
  'delete-dns-record': translate('ui.remove_public_network_dns_records'),
  'scale-workload': translate('ui.adjust_working_load_copy'),
  'restart-workload': translate('kubernetes.restart.title'),
  'set-cronjob-suspension': translate('kubernetes.cronjobs.suspension'),
  'set-node-scheduling': translate('kubernetes.nodes.scheduling_operation'),
  'drain-node': translate('kubernetes.drain.action'),
  'update-dns-record': translate('ui.modify_a_public_network_dns_address_or_ttl'),
  'set-dns-record-status': translate('ui.demonet_dns_parsing'),
  'rename-load-balancer-listener': translate('ui.load_balance_listener_changed_name'),
  'set-load-balancer-tls-policy': translate('ui.load_balancer_tls_policy_change'),
  'rename-load-balancer-target-group': translate('ui.load_balance_backend_group_rename'),
  'set-load-balancer-backend-weight': translate('ui.modify_backend_member_weights'),
  'detach-load-balancer-backend': translate('ui.untie_the_backend_members'),
  'attach-load-balancer-backend': translate('ui.add_backend_member'),
  'create-subnet': translate('ui.create_subnet'),
  'delete-network': translate('ui.delete_vpc'),
  'delete-subnet': translate('ui.remove_subnet'),
  'delete-security-group': translate('ui.remove_security_group'),
  'create-snapshot': translate('ui.create_a_cloud_screenshot'),
  'delete-snapshot': translate('ui.remove_cloudshot'),
  'delete-image': translate('ui.remove_your_own_image'),
  'create-image': translate('ui.production_of_system_disk_images'),
  'copy-image': translate('ui.cross_geographical_reproduction_images'),
  'restore-snapshot': translate('ui.restore_the_cloud_from_the_snapshot'),
  'rollback-snapshot': translate('ui.roll_back_to_the_clouds'),
  'create-security-group': translate('ui.create_security_group'),
  'create-security-group-rule': translate('ui.create_safety_group_rules'),
  'create-elastic-ip': translate('ui.request_elastic_ip'),
  'release-elastic-ip': translate('ui.release_elastic_ip'),
  'bind-elastic-ip': translate('ui.bind_elastic_ip'),
  'unbind-elastic-ip': translate('ui.unbind_elastic_ip'),
  'revoke-security-group-rule': translate('ui.revoke_the_security_team_rules'),
  'attach-volume': translate('ui.wallet'),
  'detach-volume': translate('ui.unroll'),
}
