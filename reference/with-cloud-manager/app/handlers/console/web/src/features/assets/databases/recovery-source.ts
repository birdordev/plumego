import type { z } from 'zod'
import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import type { databaseRestoreWindowsSchema } from './schema'

type Snapshot = z.infer<typeof databaseRestoreWindowsSchema>
export type DatabaseRecoverySource = { kind: 'time'; snapshot: Snapshot } | { kind: 'backup'; id: string; observedAt: string }

export function restoreSource(source: DatabaseRecoverySource, data: FormData, timeStep: string) {
  if (source.kind === 'backup') return { observed_at: source.observedAt, backup_id: source.id }
  const time = Date.parse(formText(data, 'time') + 'Z')
  if (timeStep === '1' && Number.isFinite(time) && time % 1000 !== 0) {
    throw new Error(translate('ui.the_return_time_of_the_cloud_manufacturer_must_be_precise_to_the'))
  }
  if (!source.snapshot.windows.some((window) => time >= Date.parse(window.start_at) && time <= Date.parse(window.end_at))) {
    throw new Error(translate('ui.the_recovery_period_must_be_within_the_recoverable_period_provide'))
  }
  return { observed_at: source.snapshot.observed_at, restore_time: new Date(time).toISOString() }
}
