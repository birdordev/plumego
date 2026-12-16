import { z } from 'zod'
import { time } from '@/shared/api/fields'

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
  status: z.enum(['waiting', 'unreadable', 'running', 'interrupted', 'complete', 'capture_failed', 'remote_failed', 'overdue']),
  expected_slot: time.optional(),
  next_due: time.optional(),
  receipt: z.object({
    next_due: time,
    current: attempt,
    last_success: attempt.optional(),
  }).optional(),
})
