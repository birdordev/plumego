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
  'site-gateway': translate('delivery.gateway'),
  'site-postgres-restore': translate('delivery.postgres'),
  'kubernetes-install': translate('delivery.kubernetes_install'),
  'kubernetes-release': translate('pod.release_operation'),
}

export const operationActions: Readonly<Record<string, string | undefined>> = {
  install: translate('delivery.install'),
  apply: translate('delivery.apply'),
  restore: translate('delivery.restore'),
  deploy: translate('pod.release_deploy'),
  rollback: translate('pod.release_rollback'),
  recreate: translate('delivery.upgrade'),
  start: translate('delivery.start'),
  stop: translate('delivery.stop'),
  'remove-volume': translate('delivery.remove_volume'),
}

export const receiptStates: Readonly<Record<string, string | undefined>> = {
  running: translate('ui.running'),
  restored: translate('ui.restored'),
  stopped: translate('ui.local_stopped'),
  absent: translate('delivery.absent'),
  precondition_failed: translate('delivery.precondition_failed'),
  unverified: translate('delivery.reconcile'),
}
