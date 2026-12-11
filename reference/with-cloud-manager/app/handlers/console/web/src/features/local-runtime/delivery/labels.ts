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
  'site-container': translate('delivery.container_action'),
  'site-content': translate('delivery.site_content'),
  'workspace-text-edit': translate('workspace_files.title'),
  'workspace-copy': translate('workspace_files.copy_title'),
  'workspace-recycle': translate('workspace_files.recycle_title'),
  'workspace-blob-upload': translate('workspace_files.upload_title'),
  'site-systemd': translate('delivery.host_service'),
  'site-project-release': translate('delivery.project_release'),
  'colima-profile': translate('ui.local_colima_profile'),
  'lima-vm': translate('ui.local_lima_vm'),
  'site-gateway': translate('delivery.gateway'),
  'site-firewall': translate('firewall.change_title'),
  'site-mysql-restore': translate('delivery.mysql_restore'),
  'site-postgres-restore': translate('delivery.postgres'),
  'site-postgres-stream-restore': translate('delivery.postgres'),
  'kubernetes-install': translate('delivery.kubernetes_install'),
  'kubernetes-release': translate('pod.release_operation'),
}

export const operationActions: Readonly<Record<string, string | undefined>> = {
  install: translate('delivery.install'),
  apply: translate('delivery.apply'),
  adopt: translate('delivery.gateway_adopt'),
  retire: translate('delivery.gateway_retire'),
  publish: translate('delivery.publish'),
  edit: translate('workspace_files.edit'),
  upload: translate('workspace_files.upload_title'),
  copy: translate('workspace_files.copy_action'),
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
}

export const receiptStates: Readonly<Record<string, string | undefined>> = {
  paused: translate('delivery.container_paused'),
  published: translate('delivery.published'),
  edited: translate('workspace_files.edited'),
  uploaded: translate('workspace_files.upload_done'),
  copied: translate('workspace_files.copy_done'),
  trashed: translate('workspace_files.recycle_done'),
  running: translate('ui.running'),
  restored: translate('ui.restored'),
  rolled_back: translate('delivery.project_release_reverted'),
  retired: translate('delivery.gateway_retired'),
  guarded: translate('firewall.change_guarded'),
  firewall_reverted: translate('firewall.change_reverted'),
  stopped: translate('ui.local_stopped'),
  absent: translate('delivery.absent'),
  precondition_failed: translate('delivery.precondition_failed'),
  unverified: translate('delivery.reconcile'),
}
