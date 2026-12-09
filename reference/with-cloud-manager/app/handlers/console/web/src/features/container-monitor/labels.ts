import { translate } from '@/shared/i18n/runtime'
import { memory, milli, throughput } from '@/shared/display/monitoring-values'
import type { ContainerEvent, ContainerSample, ContainerSource, DockerContainer } from './api'

export const sourceStatus: Record<ContainerSource['status'], string> = {
  current: translate('docker_monitor.source_current'), stale: translate('docker_monitor.source_stale'),
  unavailable: translate('docker_monitor.source_unavailable'), revoked: translate('ui.local_revoked'),
}

export const stateLabels: Record<DockerContainer['state'], string> = {
  created: translate('docker_monitor.state_created'), running: translate('ui.running'),
  paused: translate('docker_monitor.state_paused'), restarting: translate('docker_monitor.state_restarting'),
  removing: translate('docker_monitor.state_removing'), exited: translate('docker_monitor.state_exited'),
  dead: translate('docker_monitor.state_dead'), unknown: translate('ui.unknown'),
}

export const healthLabels: Record<DockerContainer['health'], string> = {
  none: translate('docker_monitor.health_none'), starting: translate('docker_monitor.health_starting'),
  healthy: translate('docker_monitor.health_healthy'), unhealthy: translate('docker_monitor.health_unhealthy'),
}

export const eventLabels: Record<ContainerEvent['code'], string> = {
  discovered: translate('docker_monitor.event_discovered'), removed: translate('docker_monitor.event_removed'),
  state_changed: translate('docker_monitor.event_state'), health_changed: translate('docker_monitor.event_health'),
  restarted: translate('docker_monitor.event_restart'), oom_killed: translate('docker_monitor.event_oom'),
}

type Metric = Exclude<keyof ContainerSample, 'at'>
export const dockerMetrics = {
  cpu_milli: { label: translate('pod.cpu'), format: milli },
  memory_bytes: { label: translate('pod.memory'), format: memory },
  rx_bytes_per_second: { label: translate('pod.receive'), format: throughput },
  tx_bytes_per_second: { label: translate('pod.transmit'), format: throughput },
} satisfies Record<Metric, { label: string; format: (value: number) => string }>

export function formattedSample(sample: ContainerSample | undefined, metric: Metric) {
  const value = sample?.[metric]
  return value === undefined ? undefined : dockerMetrics[metric].format(value)
}

export function engineLabel(source: ContainerSource) {
  return source.colima ? translate('docker_monitor.source_colima', source.engine, source.colima)
    : translate('docker_monitor.source_docker', source.engine)
}

export function composeName(value?: string) {
  return value && value !== '_standalone' ? value : translate('docker_monitor.standalone')
}
