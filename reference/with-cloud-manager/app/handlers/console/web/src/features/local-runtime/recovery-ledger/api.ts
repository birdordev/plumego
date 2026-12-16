import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

export const recoveryKind = z.enum([
  'site-recovery-drill', 'site-pvc-recovery', 'site-postgres-pitr', 'site-mysql-pitr',
  'site-clickhouse-keeper', 'site-clickhouse-restore', 'site-cache-aof-restore',
  'site-postgres-restore', 'site-postgres-stream-restore', 'site-mysql-restore', 'site-project-data-restore',
])
export const recoveryStatus = z.enum(['requested', 'approved', 'claimed', 'uncertain', 'succeeded', 'rejected', 'cancelled'])
export const recoveryOutcome = z.enum(['met', 'missed', 'missed_rpo', 'missed_rto', 'missed_both', 'pending', 'overdue', 'reconciliation', 'unmeasured', 'unbudgeted'])
export type RecoveryOutcome = z.infer<typeof recoveryOutcome>
export const recoveryConnector = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
export const recoveryDate = z.iso.date().refine((date) => date >= '0001-01-01')
const duration = z.string().regex(/^(0|[1-9][0-9]{0,18})$/u)
export const recoveryEntry = z.strictObject({
  connector: recoveryConnector,
  id: recoveryConnector,
  kind: recoveryKind,
  target: recoveryConnector,
  status: recoveryStatus,
  created_at: time,
  write_authorized_at: time.optional(),
  wait_deadline_at: time.optional(),
  rto_deadline_at: time.optional(),
  overdue_as_of: time.optional(),
  reconciliation: z.literal(true).optional(),
  approved_until: time.optional(),
  receipt_state: z.string().min(1).max(128).optional(),
  budget: z.strictObject({ max_rpo_ms: duration, max_rto_ms: duration }).optional(),
  timeline: z.strictObject({
    recovery_point_at: time.optional(), window_start: time.optional(), window_end: time.optional(),
    replay_cutoff_at: time.optional(), last_commit_at: time.optional(), failure_at: time.optional(),
    reference_at: time.optional(), started_at: time.optional(),
  }).optional(),
  measurement: z.strictObject({
    observed_rpo_ms: duration, observed_rto_ms: duration, read_back_at: time, objectives_met: z.boolean().optional(),
  }).optional(),
}).refine((record) => !record.measurement ||
  (record.kind === 'site-project-data-restore' && !record.budget
    ? record.measurement.objectives_met === undefined
    : record.budget !== undefined && record.measurement.objectives_met !== undefined))
export const recoveryPageSize = 50
const page = z.strictObject({ items: z.array(recoveryEntry).max(recoveryPageSize), next: z.string().min(1).max(1024).optional() })

export type RecoveryEntry = z.infer<typeof recoveryEntry>

export function readRecoveryOperations(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}
