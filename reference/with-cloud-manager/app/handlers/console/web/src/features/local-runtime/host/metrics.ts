import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { HostDetails, HostServiceState } from './schema'

type NumericUnit = 'load' | 'bytes' | 'bytes_per_second' | 'drops_per_second' | 'count' | 'percent'
export type HostMetricOption = {
  key: string; metric: string; entity?: string; label: string;
} & ({ unit: NumericUnit; value?: number } | { unit: 'state'; value: HostServiceState })

const numbers = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 2 })
const percent = new Intl.NumberFormat(consoleLocale, { style: 'percent', maximumFractionDigits: 2 })
const states: Record<HostServiceState, string> = {
  active: translate('host.state.active'),
  inactive: translate('host.state.inactive'),
  failed: translate('host.state.failed'),
  activating: translate('host.state.activating'),
  deactivating: translate('host.state.deactivating'),
  reloading: translate('host.state.reloading'),
  maintenance: translate('host.state.maintenance'),
  refreshing: translate('host.state.refreshing'),
  unavailable: translate('host.state.unavailable'),
  unknown: translate('host.state.unknown'),
}

function bytes(value: number) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  const power = value === 0 ? 0 : Math.min(units.length - 1, Math.max(0, Math.floor(Math.log(value) / Math.log(1024))))
  return numbers.format(value / 1024 ** power) + ' ' + units[power]
}

export function formatHostMetric(value: number | HostServiceState | undefined, unit: HostMetricOption['unit']): string {
  if (value === undefined) return translate('host.sample_missing')
  if (typeof value === 'string') return states[value]
  switch (unit) {
    case 'load': return numbers.format(value / 1000)
    case 'percent': return percent.format(value / 10_000)
    case 'bytes': return bytes(value)
    case 'bytes_per_second': return translate('host.per_second', bytes(value))
    case 'drops_per_second': return translate('host.per_second', numbers.format(value))
    default: return numbers.format(value)
  }
}

export function hostMetricOptions(details: HostDetails): HostMetricOption[] {
  const options: HostMetricOption[] = []
  const numeric = (metric: string, label: string, unit: NumericUnit, value?: number, entity?: string, entityName = entity) => {
    options.push({ metric, label: entityName ? translate('host.named_metric', entityName, label) : label,
      unit, value, entity, key: entity ? metric + ':' + entity : metric })
  }
  numeric('load_1m', translate('host.load_1m'), 'load', details.load?.one_milli)
  numeric('load_5m', translate('host.load_5m'), 'load', details.load?.five_milli)
  numeric('load_15m', translate('host.load_15m'), 'load', details.load?.fifteen_milli)
  numeric('tasks_runnable', translate('host.tasks_runnable'), 'count', details.tasks?.runnable)
  numeric('tasks_total', translate('host.tasks_total'), 'count', details.tasks?.total)
  for (const [entity, label, modes] of [
    ['cpu', translate('host.pressure_cpu'), ['some']],
    ['memory', translate('host.pressure_memory'), ['some', 'full']],
    ['io', translate('host.pressure_io'), ['some', 'full']],
  ] as const) {
    const sample = details.pressure?.[entity]
    for (const mode of modes) {
      const windows = sample?.[mode]
      const message = mode === 'some' ? translate('host.pressure_some') : translate('host.pressure_full')
      for (const [seconds, field, window] of [
        [10, 'ten_second_bps', translate('host.pressure_10s')],
        [60, 'sixty_second_bps', translate('host.pressure_60s')],
        [300, 'three_hundred_second_bps', translate('host.pressure_300s')],
      ] as const) {
        numeric('pressure_' + mode + '_' + seconds + 's', translate('host.named_metric', message, window),
          'percent', windows?.[field], entity, label)
      }
    }
  }
  numeric('swap_used', translate('host.swap_used'), 'bytes', details.swap?.used_bytes)
  numeric('swap_total', translate('host.swap_total'), 'bytes', details.swap?.total_bytes)
  for (const [name, disk] of Object.entries(details.disks ?? {})) {
    numeric('disk_read', translate('host.disk_read'), 'bytes_per_second', disk?.read_bytes_per_second, name)
    numeric('disk_write', translate('host.disk_write'), 'bytes_per_second', disk?.write_bytes_per_second, name)
  }
  for (const [name, network] of Object.entries(details.interfaces ?? {})) {
    numeric('network_receive', translate('host.network_receive'), 'bytes_per_second', network?.receive_bytes_per_second, name)
    numeric('network_transmit', translate('host.network_transmit'), 'bytes_per_second', network?.transmit_bytes_per_second, name)
    numeric('network_receive_drops', translate('host.network_receive_drops'), 'drops_per_second', network?.receive_drops_per_second, name)
    numeric('network_transmit_drops', translate('host.network_transmit_drops'), 'drops_per_second', network?.transmit_drops_per_second, name)
  }
  for (const [name, fs] of Object.entries(details.filesystems ?? {})) {
    numeric('filesystem_used', translate('host.filesystem_used'), 'bytes', fs?.used_bytes, name)
    numeric('filesystem_available', translate('host.filesystem_available'), 'bytes', fs?.available_bytes, name)
    numeric('filesystem_total', translate('host.filesystem_total'), 'bytes', fs?.total_bytes, name)
    numeric('filesystem_used_inodes', translate('host.filesystem_used_inodes'), 'count', fs?.used_inodes, name)
    numeric('filesystem_total_inodes', translate('host.filesystem_total_inodes'), 'count', fs?.total_inodes, name)
  }
  for (const [entity, value] of Object.entries(details.services ?? {})) {
    options.push({ key: 'service_state:' + entity, metric: 'service_state', entity, label: entity, unit: 'state', value })
  }
  return options
}
