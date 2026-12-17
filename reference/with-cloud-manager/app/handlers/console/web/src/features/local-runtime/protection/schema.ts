import { z } from 'zod'
import { time } from '@/shared/api/fields'

const count = z.int().nonnegative()
const size = z.string().regex(/^(0|[1-9][0-9]{0,18})$/u).refine((value) => value.length < 19 || value <= '9223372036854775807')
const usage = z.strictObject({
  snapshots: count, max_snapshots: count.max(100000),
  published_bytes: size, staged_bytes: size, retired_bytes: size, max_bytes: size,
  retention: z.boolean(), protected: count, unresolved_protected: count,
  unverified: count, candidates: count, pending_reclaim: count, blocked_reclaim: count,
}).refine((value) => value.protected + value.candidates <= value.snapshots &&
  (value.retention || !(value.protected || value.unresolved_protected || value.unverified ||
    value.candidates || value.pending_reclaim || value.blocked_reclaim)))

export const repositoryAudit = z.strictObject({
  schedule: z.string(), checked_at: time, state: z.enum(['complete', 'failed', 'running']),
  usage: usage.optional(),
}).refine((value) => (value.state === 'complete') === !!value.usage)

const attempt = z.object({
  slot: time,
  started_at: time,
  finished_at: time.optional(),
  state: z.enum(['running', 'complete', 'capture_failed', 'remote_failed']),
  quota_limit: z.enum(['snapshot_count', 'snapshot_bytes']).optional(),
  backup_id: z.string().optional(),
  remote_sha256: z.string().regex(/^[a-f0-9]{64}$/u).optional(),
  remote_verification: z.enum(['manifest', 'payload']).optional(),
  recovery_point: z.object({ id: z.string() }).optional(),
}).refine((value) => !value.quota_limit || value.state === 'capture_failed')
  .refine((value) => !value.remote_verification || value.state === 'complete' && !!value.remote_sha256)

export const protectionObservation = z.object({
  audit: repositoryAudit.optional(),
  status: z.enum(['waiting', 'unreadable', 'running', 'interrupted', 'complete', 'capture_failed', 'remote_failed', 'overdue']),
  expected_slot: time.optional(),
  next_due: time.optional(),
  receipt: z.object({
    next_due: time,
    current: attempt,
    last_success: attempt.optional(),
  }).optional(),
})
