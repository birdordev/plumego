import { translate } from '@/shared/i18n/runtime'

const resources = [
  { entity: 'cpu', label: translate('host.pressure_cpu'), modes: ['some'] },
  { entity: 'memory', label: translate('host.pressure_memory'), modes: ['some', 'full'] },
  { entity: 'io', label: translate('host.pressure_io'), modes: ['some', 'full'] },
] as const

const windows = [
  { seconds: 10, field: 'ten_second_bps', label: translate('host.pressure_10s') },
  { seconds: 60, field: 'sixty_second_bps', label: translate('host.pressure_60s') },
  { seconds: 300, field: 'three_hundred_second_bps', label: translate('host.pressure_300s') },
] as const

export const hostPressureMetrics = resources.flatMap(({ entity, label, modes }) => modes.flatMap((mode) =>
  windows.map(({ seconds, field, label: window }) => ({
    entity, mode, field, entityName: label,
    metric: `pressure_${mode}_${seconds}s` as const,
    threshold: `pressure_${entity}_${mode}_${seconds}s` as const,
    name: translate('host.named_metric', mode === 'some' ? translate('host.pressure_some') : translate('host.pressure_full'), window),
  })),
))
