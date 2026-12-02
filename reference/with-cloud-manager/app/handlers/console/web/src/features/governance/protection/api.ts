import { z } from 'zod'
import { account, time } from '../../../shared/api/fields'

const status = z.enum(['ready', 'outdated', 'missing', 'stale', 'unobserved', 'unsupported'])
export const protectionEvidence = z.object({
  status, observed_at: time.optional(), latest_evidence_at: time.optional(),
  scope: z.enum(['instance', 'source_instance']).optional(), schedule_enabled: z.boolean().optional(),
  last_refresh_outcome: z.enum(['success', 'failure', 'throttled']).optional(), last_refresh_at: time.optional(),
})
const count = z.int().nonnegative()
export const protectionCounts = z.object({ ready: count, outdated: count, missing: count, stale: count, unobserved: count, unsupported: count })
export const protectionSummary = z.object({ total: count, inventory_unavailable: count, refresh_failed: count, backups: protectionCounts })
export const protectionItem = z.object({
  id: z.string(), name: z.string(), account, region: z.string(), provider: z.string(),
  engine: z.string(), product: z.string(), inventory_available: z.boolean(),
  backups: protectionEvidence,
})
export const protectionReportFields = {
  as_of: time, window_seconds: z.int().min(60).max(604800),
  max_age_seconds: z.int().min(60).max(2592000),
}

export type ProtectionEvidence = z.infer<typeof protectionEvidence>
