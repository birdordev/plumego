import { translate } from '@/shared/i18n/runtime'

export const protectionStatuses = {
  waiting: translate('protection_status.waiting'),
  unreadable: translate('protection_status.unreadable'),
  running: translate('protection_status.running'),
  interrupted: translate('protection_status.interrupted'),
  complete: translate('protection_status.complete'),
  capture_failed: translate('protection_status.capture_failed'),
  remote_failed: translate('protection_status.remote_failed'),
  overdue: translate('protection_status.overdue'),
}
