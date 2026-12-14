import { translate } from '@/shared/i18n/runtime'

export const hostThresholdMetrics = {
  cpu_milli: { name: translate('host_threshold.cpu'), max: 100_000_000, initial: 1000 },
  memory_mib: { name: translate('host_threshold.memory'), max: 8_589_934_591, initial: 1024 },
  filesystem_bp: { name: translate('host_threshold.filesystem'), max: 10_000, initial: 9000 },
}
