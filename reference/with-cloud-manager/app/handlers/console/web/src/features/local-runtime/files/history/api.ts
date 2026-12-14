import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { workspaceWriteActions } from '../workspace-write-actions'

export const historyActions = workspaceWriteActions
export const historyStatuses = ['requested', 'approved', 'claimed', 'succeeded', 'rejected', 'uncertain', 'cancelled'] as const

const path = z.string().min(1).max(512)
const history = z.strictObject({
  items: z.array(z.strictObject({
    id: z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/u),
    kind: z.enum(['workspace-text-edit', 'workspace-blob-upload', 'workspace-copy',
      'workspace-move', 'workspace-archive', 'workspace-recycle']),
    action: z.enum(historyActions),
    source: path.optional(),
    resource: path,
    status: z.enum(historyStatuses),
    created_at: time,
    receipt_state: z.string().min(1).max(128).optional(),
  })).max(50),
  next: z.string().min(1).max(1024).optional(),
})

export function readWorkspaceOperationHistory(target: string, signal: AbortSignal) {
  return request(target, { signal }, history)
}
