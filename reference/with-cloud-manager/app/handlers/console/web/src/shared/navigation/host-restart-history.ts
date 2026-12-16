import { time } from '@/shared/api/fields'

const resourceID = /^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,255}$/u
const serviceID = /^[A-Za-z0-9][A-Za-z0-9_.@-]{0,119}\.service$/u
const minute = 60_000
export const hostRestartFilterFields = ['restart_host', 'restart_service', 'restart_until'] as const

export type HostRestartHistoryFocus = { resource: string; service: string; until: string }

export function readHostRestartFocus(query: URLSearchParams): HostRestartHistoryFocus | undefined {
  const [[resource, ...extraHosts], [service, ...extraServices], [until, ...extraBounds]] =
    hostRestartFilterFields.map((field) => query.getAll(field))
  if (extraHosts.length || extraServices.length || extraBounds.length) return
  if (!resource || !resourceID.test(resource) || !service || !serviceID.test(service) ||
    !until || !time.safeParse(until).success || Date.parse(until) % minute !== 0) return
  return { resource, service, until }
}

export function hostRestartHistoryQuery(subject: string, service: string, windowEnd: string) {
  const separator = subject.indexOf('/')
  const suffix = '/service_restart_increase'
  if (separator < 1 || !subject.endsWith(suffix)) return
  const resource = subject.slice(separator + 1, -suffix.length)
  const end = Date.parse(windowEnd)
  if (!Number.isFinite(end)) return
  // 右边界是排他的。保留触发结束分钟及其后十五分钟。
  const until = new Date(end + 16 * minute).toISOString()
  const query = new URLSearchParams({ connector: subject.slice(0, separator), restart_host: resource, restart_service: service, restart_until: until })
  return readHostRestartFocus(query) ? query.toString() : undefined
}
