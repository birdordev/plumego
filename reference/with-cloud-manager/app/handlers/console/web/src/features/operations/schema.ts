import { z } from 'zod'
import { time } from '../../shared/api/fields'

export const operationSchema = z.object({
  id: z.string(),
  action: z.string(),
  status: z.string(),
  outcome_reason: z.string().optional(),
  queue_issue_reason: z.string().optional(),
  asset_id: z.string(),
  created_at: time,
  approval_expires_at: time.optional(),
})

export type Operation = z.infer<typeof operationSchema>
