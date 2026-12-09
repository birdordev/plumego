import { consoleLocale, translate } from '@/shared/i18n/runtime'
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
const number = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 1 })
const timestamp = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'medium' })
const tick = new Intl.DateTimeFormat(consoleLocale, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })
export const amount = (value: number) => number.format(value)
export const milli = (value: number) => translate('pod.milli', amount(value))
export function memory(value: number) {
  return value >= 1024 ** 3 ? translate('pod.gib', amount(value / (1024 ** 3))) : translate('pod.mib', amount(value / (1024 ** 2)))
}
export const dateText = (value: string) => timestamp.format(new Date(value))
export const dateTick = (value: number) => tick.format(new Date(value))
export const podReason = (pod: Pod) => pod.containers.find((item) => !item.ready && (item.reason || item.last_exit))?.reason ||
  pod.containers.find((item) => !item.ready && item.last_exit)?.last_exit || pod.reason

export function throughput(value: number) {
  return value >= 1024 ** 2 ? translate('pod.mib_per_second', amount(value / (1024 ** 2))) : translate('pod.kib_per_second', amount(value / 1024))
}
export const ratio = (value: number) => translate('pod.percent', amount(value * 100))
