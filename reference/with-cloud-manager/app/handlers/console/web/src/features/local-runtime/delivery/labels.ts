import { statuses } from '@/shared/display/status-labels'
import { translate } from '@/shared/i18n/runtime'

export const operationStatuses: Readonly<Record<string, string | undefined>> = {
  ...statuses,
  requested: translate('ui.pending_approval'),
  claimed: translate('delivery.executing'),
  uncertain: translate('delivery.reconcile'),
  cancelled: translate('delivery.cancelled'),
}

export const operationKinds: Readonly<Record<string, string | undefined>> = {
  'compose': translate('delivery.compose'),
  'site-podman-resource': translate('podman.operations'),
  'site-docker-resource': translate('docker.resources'),
  'site-container': translate('delivery.container_action'),
  'site-container-lifecycle': translate('delivery.container_lifecycle'),
  'site-content': translate('delivery.site_content'),
  'workspace-text-edit': translate('workspace_files.title'),
  'workspace-copy': translate('workspace_files.copy_title'),
  'workspace-archive': translate('workspace_files.archive_kind'),
  'workspace-move': translate('workspace_files.move_title'),
  'workspace-recycle': translate('workspace_files.recycle_title'),
  'workspace-blob-upload': translate('workspace_files.upload_title'),
  'site-systemd': translate('delivery.host_service'),
  'site-process': translate('host_process.title'),
  'site-mount': translate('host_storage.mounts'),
  'site-native-lnmp-release': translate('delivery.lnmp_release'),
  'site-project-release': translate('delivery.project_release'),
  'site-project-runtime-install': translate('delivery.project_runtime_install'),
  'colima-profile': translate('ui.local_colima_profile'),
  'lima-vm': translate('ui.local_lima_vm'),
  'site-gateway': translate('delivery.gateway'),
  'site-certificate-bind': translate('certificates.binding'),
  'site-file-quarantine': translate('quarantine.title'),
  'site-firewall': translate('firewall.change_title'),
  'site-mysql-restore': translate('delivery.mysql_restore'),
  'site-postgres-restore': translate('delivery.postgres'),
  'site-postgres-stream-restore': translate('delivery.postgres'),
  'site-recovery-drill': translate('delivery.site_recovery_drill'),
  'site-pvc-recovery': translate('delivery.pvc_recovery'),
  'site-postgres-pitr': translate('delivery.postgres_pitr'),
  'site-mysql-pitr': translate('delivery.mysql_pitr'),
  'site-clickhouse-keeper': translate('delivery.clickhouse_keeper'),
  'site-cache-aof-restore': translate('delivery.cache_aof_restore'),
  'site-clickhouse-restore': translate('delivery.ch_restore'),
  'kubernetes-install': translate('delivery.kubernetes_install'),
  'kubernetes-release': translate('pod.release_operation'),
}

export const operationActions: Readonly<Record<string, string | undefined>> = {
  mount: translate('host_storage.mount_action'),
  unmount: translate('host_storage.unmount_action'),
  'enable-mount-at-boot': translate('host_storage.boot_enable'),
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
  volume_mounted: translate('host_storage.mounted'),
  volume_unmounted: translate('host_storage.unmounted'),
  mount_boot_enabled: translate('host_storage.boot_enabled'),
  mount_boot_disabled: translate('host_storage.boot_disabled'),
  mount_not_dispatched: translate('host_storage.not_dispatched'),
  process_terminated: translate('host_process.terminated'),
  process_not_dispatched: translate('host_process.not_dispatched'),
  boot_enabled: translate('host_service.boot_enabled'),
  boot_disabled: translate('host_service.boot_disabled'),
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
  running: translate('ui.running'),
  restored: translate('ui.restored'),
  installed: translate('delivery.runtime_installed'),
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
  rolled_back: translate('delivery.project_release_reverted'),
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
  precondition_failed: translate('delivery.precondition_failed'),
  generated: translate('certificate_generation.generated'),
  unverified: translate('delivery.reconcile'),
}

export function operationActionLabel(kind: string, action: string) {
  if (kind === 'site-container-lifecycle') {
    if (action === 'create') return translate('delivery.container_create')
    if (action === 'retire') return translate('delivery.container_retire')
  }
  return operationActions[action] ?? action
}

export function operationReceiptLabel(kind: string, state: string) {
  if (kind === 'site-container-lifecycle' && state === 'retired') return translate('delivery.container_retired')
  if (kind === 'site-certificate-bind') {
    if (state === 'bound') return translate('certificates.bound')
    if (state === 'acme_managed') return translate('certificates.acme_managed')
    if (state === 'rolled_back') return translate('certificates.binding_restored')
  }
  return receiptStates[state] ?? state
}
