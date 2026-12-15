import { z } from 'zod'
import { time } from '@/shared/api/fields'

const maxAge = z.number().int().min(1).max(86_400)
const report = z.strictObject({
  health: z.enum(['healthy', 'lagging', 'failed', 'stale']),
  state: z.enum(['caught_up', 'backlog', 'failed']),
  checked_at: time,
  last_caught_up_at: time.optional(),
  backlog_since: time.optional(),
  pending_logs: z.number().int().min(0).max(4096),
})

export const mysqlArchiveObservation = z.strictObject({
  status: z.enum(['missing', 'unreadable', 'observed']),
  report: report.optional(),
  max_status_age_seconds: maxAge,
  max_backlog_age_seconds: maxAge,
}).refine((value) => (value.status === 'observed') === (value.report !== undefined))
