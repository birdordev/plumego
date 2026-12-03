import { z } from 'zod'
import { time } from '../../shared/api/fields'

export const operationSchema = z.object({
  id: z.string(),
  action: z.string(),
  status: z.string(),
  outcome_reason: z.string().optional(),
  queue_issue_reason: z.string().optional(),
  asset_id: z.string(),
  account: z.string().optional(),
  region: z.string().optional(),
  resource_kind: z.string().optional(),
  volume_id: z.string().optional(),
  device: z.string().optional(),
  created_at: time,
  updated_at: time.optional(),
  approval_expires_at: time.optional(),
})

export type Operation = z.infer<typeof operationSchema>
