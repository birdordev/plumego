import { z } from 'zod'
import { time } from '@/shared/api/fields'

const report = z.strictObject({
  state: z.enum(['healthy', 'backlog', 'lagging', 'disabled', 'failed', 'awaiting_archive', 'archive_unverified']),
  checked_at: time,
  last_archived_at: time.optional(),
  last_failed_at: time.optional(),
  oldest_pending_at: time.optional(),
  pending_files: z.number().int().nonnegative(),
})

const threshold = z.number().int().min(1).max(86_400)

export const postgresWALObservation = z.discriminatedUnion('status', [
  z.strictObject({ status: z.literal('observed'), report, max_backlog_age_seconds: threshold }),
  z.strictObject({ status: z.literal('unavailable'), max_backlog_age_seconds: threshold }),
])
