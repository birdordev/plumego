import { z } from 'zod'
import { bucketRetentionState } from '@/shared/api/bucket-data-protection'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'

const retention = z.object({
  state: bucketRetentionState,
  period: z.number().int().min(1).max(36500).optional(),
  unit: z.enum(['days', 'years']).optional(),
}).refine(({ state, period, unit }) => {
  if ((period === undefined) !== (unit === undefined)) return false
  if (state === 'unconfigured') return period === undefined
  if (state === 'object_lock') return unit !== 'years' || (period ?? 0) <= 100
  return unit === 'days' && (period ?? 0) <= 25550
})

const snapshot = z.object({ retention, observed_at: time })
export type BucketRetention = z.infer<typeof retention>

export function readBucketRetention(target: string, signal: AbortSignal) {
  return request(target, { signal }, snapshot)
}
