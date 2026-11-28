import { translate } from '../../../shared/i18n/runtime'
import type { Asset } from '../types'

export function volumeSummaryText(volume: Asset['volume']): string {
  if (!volume) return ''
  const usage = volume.usage === 'system' ? translate('ui.system_disk') : volume.usage === 'data' ? translate('ui.data_disk') : undefined
  const boot = volume.bootable === undefined ? undefined : volume.bootable ? translate('ui.activable') : translate('ui.cannot_start')
  const capacity = volume.size_gib === undefined ? undefined : `${volume.size_gib} GiB`
  return [capacity, volume.storage_class, usage, boot].filter(Boolean).join(' · ')
}

export function VolumeSummary({ volume }: { volume: NonNullable<Asset['volume']> }) {
  const details = volumeSummaryText(volume)
  return details ? <span className="minor">{details}</span> : null
}
