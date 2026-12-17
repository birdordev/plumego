import { statuses } from '@/shared/display/status-labels'
import { translate } from '@/shared/i18n/runtime'

export const operationStatuses: Readonly<Record<string, string | undefined>> = {
  ...statuses,
  requested: translate('ui.pending_approval'),
  claimed: translate('delivery.executing'),
  uncertain: translate('delivery.reconcile'),
  cancelled: translate('delivery.cancelled'),
}

const operationKinds: Readonly<Record<string, (() => string) | undefined>> = {
  'compose': () => translate('delivery.compose'),
  'compose-volume': () => translate('delivery.compose'),
  'site-podman-resource': () => translate('podman.operations'),
  'site-docker-resource': () => translate('docker.resources'),
  'site-container': () => translate('delivery.container_action'),
  'site-container-lifecycle': () => translate('delivery.container_lifecycle'),
  'site-content': () => translate('delivery.site_content'),
  'workspace-text-edit': () => translate('workspace_files.title'),
  'workspace-copy': () => translate('workspace_files.copy_title'),
  'workspace-archive': () => translate('workspace_files.archive_kind'),
  'workspace-move': () => translate('workspace_files.move_title'),
  'workspace-recycle': () => translate('workspace_files.recycle_title'),
  'workspace-blob-upload': () => translate('workspace_files.upload_title'),
  'site-systemd': () => translate('delivery.host_service'),
  'site-postgres-membership': () => translate('postgres_access.memberships'),
  'site-postgres-database-acl': () => translate('postgres_access.manage_database_acl'),
  'site-mysql-database-acl': () => translate('mysql_inventory.manage_grants'),
  'site-mysql-database': () => translate('mysql_inventory.title'),
  'site-postgres-role': () => translate('postgres_access.create_group_role'),
  'site-process': () => translate('host_process.title'),
  'site-mount': () => translate('host_storage.mounts'),
  'site-native-lnmp-reclaim-cancel': () => translate('delivery.native_reclaim_cancel_action'),
  'site-native-lnmp-provision': () => translate('delivery.lnmp_provision'),
  'site-native-lnmp-database-init': () => translate('delivery.lnmp_database_init'),
  'site-native-lnmp-package-install': () => translate('delivery.lnmp_packages'),
  'site-native-lnmp-release': () => translate('delivery.lnmp_release'),
  'site-project-data-restore': () => translate('project_data_restore.action'),
  'site-project-release': () => translate('delivery.project_release'),
  'site-project-runtime-install': () => translate('delivery.project_runtime_install'),
  'site-kiri': () => 'Kiri',
  'colima-profile': () => translate('ui.local_colima_profile'),
  'lima-vm': () => translate('ui.local_lima_vm'),
  'site-gateway': () => translate('delivery.gateway'),
  'site-certificate-bind': () => translate('certificates.binding'),
  'site-file-quarantine': () => translate('quarantine.title'),
  'site-firewall': () => translate('firewall.change_title'),
  'site-mysql-restore': () => translate('delivery.mysql_restore'),
  'site-postgres-restore': () => translate('delivery.postgres'),
  'site-postgres-stream-restore': () => translate('delivery.postgres'),
  'site-recovery-drill': () => translate('delivery.site_recovery_drill'),
  'site-pvc-recovery': () => translate('delivery.pvc_recovery'),
  'site-postgres-pitr': () => translate('delivery.postgres_pitr'),
  'site-mysql-pitr': () => translate('delivery.mysql_pitr'),
  'site-clickhouse-keeper': () => translate('delivery.clickhouse_keeper'),
  'site-cache-aof-restore': () => translate('delivery.cache_aof_restore'),
  'site-clickhouse-restore': () => translate('delivery.ch_restore'),
  'kubernetes-install': () => translate('delivery.kubernetes_install'),
  'kubernetes-release': () => translate('pod.release_operation'),
}

export function operationKindLabel(kind: string) {
  return Object.hasOwn(operationKinds, kind) ? operationKinds[kind]?.() ?? kind : kind
}

export const operationActions: Readonly<Record<string, string | undefined>> = {
  'cancel-reclaim': translate('delivery.native_reclaim_cancel_action'),
  provision: translate('delivery.lnmp_provision'),
  initialize: translate('delivery.lnmp_database_init'),
  mount: translate('host_storage.mount_action'),
  unmount: translate('host_storage.unmount_action'),
  'enable-mount-at-boot': translate('host_storage.boot_enable'),
  'refresh-partition-capacity': translate('host_storage.partition_refresh_action'),
  'retire-thin-pool': translate('host_storage.thin_pool_retire'),
  'create-thin-pool': translate('host_storage.thin_pool_create'),
  'grow-thin-pool': translate('host_storage.thin_pool_grow'),
  'restore-thin-cross-pool': translate('host_storage.cross_pool_action'),
  'retire-thin-snapshot': translate('host_storage.thin_snapshot_retire'),
  'restore-thin-snapshot': translate('host_storage.thin_restore_action'),
  'create-thin-snapshot': translate('host_storage.thin_snapshot_create'),
  'create-thin-volume': translate('host_storage.thin_create'),
  'create-volume-group': translate('host_storage.vg_create'),
  'retire-volume-group': translate('host_storage.vg_retire'),
  'initialize-physical-volume': translate('host_storage.lvm_init_action'),
  'attach-physical-volume': translate('host_storage.lvm_membership_attach'),
  'detach-physical-volume': translate('host_storage.lvm_membership_detach'),
  'grow-physical-volume': translate('host_storage.lvm_pv_action'),
  'grow-logical-volume': translate('host_storage.lvm_growth_action'),
  'grow-partition-online': translate('host_storage.partition_online_action'),
  'grow-partition': translate('host_storage.partition_grow_action'),
  'grow-filesystem': translate('host_storage.grow_action'),
  'disable-mount-at-boot': translate('host_storage.boot_disable'),
  terminate: translate('host_process.terminate'),
  'enable-at-boot': translate('host_service.boot_enable'),
  'disable-at-boot': translate('host_service.boot_disable'),
  install: translate('delivery.install'),
  uninstall: translate('compose_uninstall.action'),
  apply: translate('delivery.apply'),
  adopt: translate('delivery.gateway_adopt'),
  bind: translate('certificates.bind'),
  automate: translate('certificates.acme_enable'),
  generate: translate('certificate_generation.open'),
  retire: translate('delivery.gateway_retire'),
  publish: translate('delivery.publish'),
  archive: translate('workspace_files.archive_title'),
  extract: translate('workspace_files.extract_title'),
  edit: translate('workspace_files.edit'),
  upload: translate('workspace_files.upload_title'),
  copy: translate('workspace_files.copy_action'),
  move: translate('workspace_files.move_title'),
  quarantine: translate('quarantine.title'),
  trash: translate('workspace_files.recycle_action'),
  pause: translate('delivery.pause_container'),
  resume: translate('delivery.resume_container'),
  restart: translate('delivery.restart'),
  restore: translate('delivery.restore'),
  deploy: translate('pod.release_deploy'),
  rollback: translate('pod.release_rollback'),
  recreate: translate('delivery.upgrade'),
  start: translate('delivery.start'),
  stop: translate('delivery.stop'),
  'remove-volume': translate('delivery.remove_volume'),
  'pull-image': translate('podman.pull_image'),
  'remove-image': translate('podman.remove_image'),
  'create-network': translate('podman.create_network'),
  'remove-network': translate('podman.remove_network'),
  'create-volume': translate('podman.create_volume'),
}

export const receiptStates: Readonly<Record<string, string | undefined>> = {
  partition_capacity_refreshed: translate('host_storage.partition_refreshed'),
  partition_grown: translate('host_storage.partition_grown'),
  thin_pool_retired: translate('host_storage.thin_pool_retired'),
  thin_pool_created: translate('host_storage.thin_pool_created'),
  thin_pool_grown: translate('host_storage.thin_pool_grown'),
  thin_cross_pool_restored: translate('host_storage.cross_pool_complete'),
  thin_snapshot_retired: translate('host_storage.thin_snapshot_retired'),
  thin_snapshot_restored: translate('host_storage.thin_snapshot_restored'),
  thin_snapshot_created: translate('host_storage.thin_snapshot_created'),
  thin_volume_created: translate('host_storage.thin_created'),
  volume_group_created: translate('host_storage.vg_created'),
  volume_group_retired: translate('host_storage.vg_retired'),
  physical_volume_initialized: translate('host_storage.lvm_initialized'),
  physical_volume_attached: translate('host_storage.lvm_member_attached'),
  physical_volume_detached: translate('host_storage.lvm_member_detached'),
  physical_volume_grown: translate('host_storage.lvm_pv_grown'),
  logical_volume_grown: translate('host_storage.lvm_grown'),
  volume_grown: translate('host_storage.grown'),
  volume_mounted: translate('host_storage.mounted'),
  volume_unmounted: translate('host_storage.unmounted'),
  mount_boot_enabled: translate('host_storage.boot_enabled'),
  mount_boot_disabled: translate('host_storage.boot_disabled'),
  mount_not_dispatched: translate('host_storage.not_dispatched'),
  process_terminated: translate('host_process.terminated'),
  process_not_dispatched: translate('host_process.not_dispatched'),
  boot_enabled: translate('host_service.boot_enabled'),
  boot_disabled: translate('host_service.boot_disabled'),
  compose_version_mismatch: translate('delivery.compose_version_mismatch'),
  compose_deployment_failed: translate('delivery.compose_deployment_failed'),
  compose_image_preparation_failed: translate('delivery.compose_image_preparation_failed'),
  paused: translate('delivery.container_paused'),
  published: translate('delivery.published'),
  edited: translate('workspace_files.edited'),
  uploaded: translate('workspace_files.upload_done'),
  copied: translate('workspace_files.copy_done'),
  archived: translate('workspace_files.archived'),
  extracted: translate('workspace_files.extracted'),
  moved: translate('workspace_files.move_done'),
  isolated: translate('quarantine.isolated'),
  quarantine_not_dispatched: translate('quarantine.not_dispatched'),
  trashed: translate('workspace_files.recycle_done'),
  active: translate('delivery.lnmp_active'),
  registered: translate('project_registration.registered'),
  running: translate('ui.running'),
  restored: translate('ui.restored'),
  installed: translate('delivery.runtime_installed'),
  initialized: translate('delivery.lnmp_database_initialized'),
  lnmp_reclaim_cancelled: translate('delivery.native_reclaim_cancelled'),
  lnmp_reclaim_cancel_not_dispatched: translate('delivery.native_reclaim_cancel_not_dispatched'),
  lnmp_reclaim_cancel_too_late: translate('delivery.native_reclaim_cancel_too_late'),
  lnmp_provision_not_dispatched: translate('delivery.lnmp_provision_not_dispatched'),
  lnmp_provision_preflight: translate('delivery.lnmp_provision_preflight_pending'),
  lnmp_provision_packages: translate('delivery.lnmp_provision_packages'),
  lnmp_provision_database: translate('delivery.lnmp_provision_database'),
  lnmp_provision_bundle: translate('delivery.lnmp_provision_bundle'),
  lnmp_provision_release: translate('delivery.lnmp_provision_release'),
  lnmp_database_not_dispatched: translate('delivery.lnmp_database_not_dispatched'),
  lnmp_package_not_dispatched: translate('delivery.lnmp_packages_not_dispatched'),
  runtime_install_not_dispatched: translate('delivery.runtime_not_dispatched'),
  service_not_dispatched: translate('host_service.not_dispatched'),
  pvc_recovery_not_dispatched: translate('delivery.pvc_recovery_not_dispatched'),
  postgres_pitr_not_dispatched: translate('delivery.postgres_pitr_not_dispatched'),
  mysql_pitr_not_dispatched: translate('delivery.mysql_pitr_not_dispatched'),
  clickhouse_keeper_not_dispatched: translate('delivery.clickhouse_keeper_not_dispatched'),
  cache_aof_not_dispatched: translate('delivery.cache_aof_not_dispatched'),
  clickhouse_restore_not_dispatched: translate('delivery.ch_restore_not_dispatched'),
  container_lifecycle_not_dispatched: translate('delivery.container_lifecycle_not_dispatched'),
  created: translate('delivery.container_created'),
  recovery_objectives_missed: translate('delivery.recovery_objectives_missed'),
  recovery_files_pending: translate('delivery.recovery_files_pending'),
  rolled_back: translate('delivery.project_release_reverted'),
  nginx_reload_pending: translate('native_lnmp_receipt.reload_pending'),
  install_absent: translate('native_lnmp_receipt.install_absent'),
  previous_release_active: translate('native_lnmp_receipt.previous_release_active'),
  retired: translate('delivery.gateway_retired'),
  guarded: translate('firewall.change_guarded'),
  firewall_confirmed: translate('firewall.change_confirmed'),
  firewall_not_dispatched: translate('firewall.change_not_dispatched'),
  gateway_release_not_dispatched: translate('gateway_release.not_dispatched'),
  firewall_reverted: translate('firewall.change_reverted'),
  stopped: translate('ui.local_stopped'),
  uninstalled: translate('compose_uninstall.succeeded'),
  present: translate('podman.present'),
  absent: translate('delivery.absent'),
  membership_granted: translate('postgres_access.membership_granted'),
  membership_revoked: translate('postgres_access.membership_revoked'),
  database_privilege_granted: translate('postgres_access.database_privilege_granted'),
  database_privilege_revoked: translate('postgres_access.database_privilege_revoked'),
  role_created: translate('postgres_access.group_role_created'),
  precondition_failed: translate('delivery.precondition_failed'),
  generated: translate('certificate_generation.generated'),
  unverified: translate('delivery.reconcile'),
}

export function operationActionLabel(kind: string, action: string) {
  if (kind === 'site-kiri') {
    switch (action) {
      case 'logs': return translate('kiri.logs')
      case 'terminal': return translate('kiri.terminal')
      case 'files': return translate('kiri.files')
      case 'files-write': return translate('kiri.files_write')
      case 'preview': return translate('kiri.preview')
      case 'share': return translate('kiri.share')
      case 'machine-create': return translate('kiri.machine_create')
      case 'machine-lease': return translate('kiri.machine_lease')
      case 'machine-start': return translate('kiri.machine_start')
      case 'machine-stop': return translate('kiri.machine_stop')
      case 'machine-delete': return translate('kiri.machine_delete')
      case 'k3s-start': return translate('kiri.k3s_start')
      case 'k3s-stop': return translate('kiri.k3s_stop')
      case 'k3s-delete': return translate('kiri.k3s_delete')
    }
  }

  if (kind === 'site-postgres-database-acl') {
    if (action === 'grant-database-privilege') return translate('postgres_access.grant_database_privilege')
    if (action === 'revoke-database-privilege') return translate('postgres_access.revoke_database_privilege')
  }
  if (kind === 'site-postgres-membership') {
    if (action === 'grant-membership') return translate('postgres_access.grant_membership')
    if (action === 'revoke-membership') return translate('postgres_access.revoke_membership')
  }
  if (kind === 'site-mysql-database-acl') {
    if (action === 'grant-database-privilege') return translate('mysql_inventory.grant_privilege')
    if (action === 'revoke-database-privilege') return translate('mysql_inventory.revoke_privilege')
  }
  if (kind === 'site-mysql-database' && action === 'create-database') return translate('mysql_inventory.create_database')
  if (kind === 'site-postgres-role' && action === 'create-role') return translate('postgres_access.create_group_role')
  if (kind === 'site-project-release' && action === 'seed-data') return translate('project_data_seed.action')
  if (kind === 'site-project-release' && action === 'restore-data') return translate('project_data_restore.action')
  if (kind === 'site-project-release' && action === 'reclaim-data') return translate('project_data_reclaim.action')
  if (kind === 'site-project-release' && action === 'backup-data') return translate('project_data_backup.action')
  if (kind === 'site-project-release' && action === 'reclaim') return translate('project_reclaim.action')
  if (kind === 'site-project-release' && action === 'retire') return translate('project_retirement.action')
  if (kind === 'site-project-release' && action === 'register') return translate('project_registration.action')
  if (kind === 'site-container-lifecycle') {
    if (action === 'create') return translate('delivery.container_create')
    if (action === 'retire') return translate('delivery.container_retire')
  }
  return operationActions[action] ?? action
}

export function operationReceiptLabel(kind: string, state: string) {
  if (kind === 'site-mysql-database-acl') {
    if (state === 'database_privilege_granted') return translate('mysql_inventory.granted_verified')
    if (state === 'database_privilege_revoked') return translate('mysql_inventory.revoked_verified')
  }
  if (kind === 'site-mysql-database' && state === 'database_created') return translate('mysql_inventory.database_created')
  if (kind === 'site-gateway' && state === 'gateway_release_reverted') return translate('gateway_release.reverted')
  if ((kind === 'site-project-release' || kind === 'site-project-data-restore') && state === 'data_restored') return translate('project_data_restore.complete')
  if ((kind === 'site-project-release' || kind === 'site-project-data-restore') && state === 'data_restore_not_published') return translate('project_data_restore.not_published')
  if (kind === 'site-project-release' && state === 'data_seeded') return translate('project_data_seed.complete')
  if (kind === 'site-project-release' && state === 'data_seed_not_published') return translate('project_data_seed.not_published')
  if (kind === 'site-project-release' && state === 'data_reclaim_not_started') return translate('project_data_reclaim.not_started')
  if (kind === 'site-project-release' && state === 'data_reclaimed') return translate('project_data_reclaim.complete')
  if (kind === 'site-project-release' && state === 'data_backed_up') return translate('project_data_backup.complete')
  if (kind === 'site-project-release' && state === 'reclaimed') return translate('project_reclaim.reclaimed')
  if (kind === 'site-project-release' && state === 'retired') return translate('project_retirement.retired')
  if (kind === 'site-container-lifecycle' && state === 'retired') return translate('delivery.container_retired')
  if (kind === 'site-certificate-bind') {
    if (state === 'bound') return translate('certificates.bound')
    if (state === 'acme_managed') return translate('certificates.acme_managed')
    if (state === 'rolled_back') return translate('certificates.binding_restored')
  }
  return receiptStates[state] ?? state
}


const mysqlObjectKinds = {
  table: () => translate('mysql_inventory.object_table'),
  column: () => translate('mysql_inventory.object_column'),
  function: () => translate('mysql_inventory.object_function'),
  procedure: () => translate('mysql_inventory.object_procedure'),
}

export function mysqlObjectKindLabel(kind: keyof typeof mysqlObjectKinds) {
  return mysqlObjectKinds[kind]()
}
