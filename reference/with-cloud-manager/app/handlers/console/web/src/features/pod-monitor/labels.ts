import { translate } from '@/shared/i18n/runtime'
import type { Pod, Scope, Container } from './api'

export const podState: Record<Pod['state'], string> = {
  ready: translate('pod.state_ready'), pending: translate('pod.state_pending'),
  unhealthy: translate('pod.state_unhealthy'), unknown: translate('ui.unknown'),
  terminating: translate('pod.state_terminating'), completed: translate('pod.state_completed'),
}
export const sources: Record<Scope['source_status'], string> = {
  current: translate('pod.source_current'), pending: translate('ui.local_pending'),
  stale: translate('pod.source_stale'), revoked: translate('ui.local_revoked'),
}
export const containerState: Record<Container['state'], string> = {
  running: translate('ui.running'), waiting: translate('pod.container_waiting'),
  terminated: translate('pod.container_terminated'), unknown: translate('ui.unknown'),
}
export const podReason = (pod: Pod) => pod.containers.find((item) => !item.ready && (item.reason || item.last_exit))?.reason ||
  pod.containers.find((item) => !item.ready && item.last_exit)?.last_exit || pod.reason
