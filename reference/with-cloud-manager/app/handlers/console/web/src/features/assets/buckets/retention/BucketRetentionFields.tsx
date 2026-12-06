import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { BucketRetention } from './schema'

const unitLabels = {
  days: (period: number) => translate('ui.bucket_retention_days', period),
  years: (period: number) => translate('ui.bucket_retention_years', period),
}

export function BucketRetentionFields({ retention }: { retention: BucketRetention }) {
  const { state, period, unit } = retention
  if (state === 'unconfigured') return null
  const label = state === 'object_lock' ? translate('ui.bucket_retention_default_period') : translate('ui.bucket_retention_period')
  const value = unit && period ? unitLabels[unit](period) : translate('ui.bucket_retention_no_default')
  return <DetailFields fields={[[label, value]]} />
}
