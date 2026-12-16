import { translate } from '@/shared/i18n/runtime'
import { memory, milli, throughput } from '@/shared/display/monitoring-values'
import type { ContainerEvent, ContainerSample, ContainerSource, RuntimeContainer } from './api'

export const sourceStatus: Record<ContainerSource['status'], string> = {
  current: translate('container_monitor.source_current'), stale: translate('container_monitor.source_stale'),
  unavailable: translate('container_monitor.source_unavailable'), revoked: translate('ui.local_revoked'),
}

export const stateLabels: Record<RuntimeContainer['state'], string> = {
  created: translate('container_monitor.state_created'), running: translate('ui.running'),
  paused: translate('container_monitor.state_paused'), restarting: translate('container_monitor.state_restarting'),
  removing: translate('container_monitor.state_removing'), exited: translate('container_monitor.state_exited'),
  dead: translate('container_monitor.state_dead'), unknown: translate('ui.unknown'),
}

export const healthLabels: Record<RuntimeContainer['health'], string> = {
  none: translate('container_monitor.health_none'), starting: translate('container_monitor.health_starting'),
  healthy: translate('container_monitor.health_healthy'), unhealthy: translate('container_monitor.health_unhealthy'),
}

export const eventLabels: Record<ContainerEvent['code'], string> = {
  discovered: translate('container_monitor.event_discovered'), removed: translate('container_monitor.event_removed'),
  state_changed: translate('container_monitor.event_state'), health_changed: translate('container_monitor.event_health'),
  restarted: translate('container_monitor.event_restart'), oom_killed: translate('container_monitor.event_oom'),
}

type Metric = Exclude<keyof ContainerSample, 'at'>
export const containerMetrics = {
  cpu_milli: { label: translate('pod.cpu'), format: milli },
  memory_bytes: { label: translate('pod.memory'), format: memory },
  rx_bytes_per_second: { label: translate('pod.receive'), format: throughput },
  tx_bytes_per_second: { label: translate('pod.transmit'), format: throughput },
} satisfies Record<Metric, { label: string; format: (value: number) => string }>

export function formattedSample(sample: ContainerSample | undefined, metric: Metric) {
  const value = sample?.[metric]
  return value === undefined ? undefined : containerMetrics[metric].format(value)
}

export function engineLabel(source: ContainerSource) {
  if (source.runtime === 'podman') return translate('container_monitor.source_podman', source.engine)
  if (source.runtime === 'containerd') {
    return translate('container_monitor.source_containerd', source.engine, source.colima ?? '—', source.namespace ?? '—')
  }
  return source.colima ? translate('container_monitor.source_colima', source.engine, source.colima)
    : translate('container_monitor.source_docker', source.engine)
}

export function composeName(value?: string) {
  return value && value !== '_standalone' ? value : translate('container_monitor.standalone')
}
