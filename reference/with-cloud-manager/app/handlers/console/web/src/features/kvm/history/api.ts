import { z } from 'zod'
import { time } from '../../../shared/api/fields'
import { request } from '../../session/client'

const revision = z.string().regex(/^[1-9][0-9]{0,18}$/)
const event = z.object({
  revision, host: z.string(), placement_id: z.string(), actor: z.string(),
  action: z.string(), state: z.string(), observation: z.string().optional(), occurred_at: time,
})
const history = z.object({
  vm_id: z.guid(), snapshot_revision: revision, events: z.array(event).max(100), next: z.string().min(1).optional(),
})

export type VMHistory = z.infer<typeof history>

export function readVMHistory(target: string, signal: AbortSignal, after?: string) {
  const query = after ? '?' + new URLSearchParams({ after }) : ''
  return request(target + '/history' + query, { signal }, history)
}
