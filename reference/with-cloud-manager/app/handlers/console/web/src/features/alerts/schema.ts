import { z } from 'zod'
import { revision, time } from '@/shared/api/fields'
import { pageSchema } from '@/shared/api/page'

export const alertPolicyID = z.string().regex(/^[a-z0-9][a-z0-9-]{0,62}$/)

export const alertSchema = z.object({
  id: z.string(),
  opened_at: time,
  rule: z.string(),
  region: z.string().optional(),
  account: z.string(),
  subject_id: z.string(),
  resource_kind: z.string(),
  asset_id: z.string().optional(),
  node_uid: z.string().optional(),
  workload_uid: z.string().optional(),
  status: z.string(),
  source_status: z.string().optional(),
  resolution_reason: z.enum(['aligned', 'monitoring_ended', 'severity_changed']).optional(),
})

const restartCount = z.number().int().min(0).max(0xffffffff)
export const serviceRestartEvidenceSchema = z.object({
  window_start: time,
  window_end: time,
  threshold: restartCount.positive(),
  services: z.array(z.object({
    name: z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.@-]{0,119}\.service$/u),
    start_count: restartCount,
    end_count: restartCount,
  })).min(1).max(8),
})
export type ServiceRestartEvidence = z.infer<typeof serviceRestartEvidenceSchema>

export const alertDetailSchema = alertSchema.extend({
  source_status: z.string(),
  revision,
  acknowledged_at: time.optional(),
  acknowledged_by: z.string().optional(),
  resolved_at: time.optional(),
  silenced_until: time.optional(),
  service_restart_evidence: serviceRestartEvidenceSchema.optional(),
  budget_scope: z.object({
    period: z.string(), source: z.enum(['native', 'focus-1.0']), currency: z.string(), basis: z.enum(['billed', 'effective']),
    center: z.string().optional(),
  }).optional(),
})

export const alertPageSchema = pageSchema(alertSchema)
