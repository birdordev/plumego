import { useState } from 'react'
import { z } from 'zod'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { request } from '../../session/client'

export const takeoverSchema = z.object({
  id: z.string(), mode: z.enum(['observe', 'platform', 'external']), coverage: z.enum(['power', 'lifecycle']).optional(),
  status: z.enum(['pending', 'approved', 'rejected']), expires_at: z.string(),
})
export const takeoverItemSchema = takeoverSchema.extend({
  account: z.string(), region: z.string(), kind: z.string(), asset_id: z.string(),
  name: z.string(), requester: z.string(), created_at: z.string(),
})
export const takeoverHistoryStates = z.enum(['approved', 'rejected', 'expired', 'stale'])
export type Takeover = z.infer<typeof takeoverSchema>
type Policy = { mode: string; coverage?: string }
type Current = Policy & { revision: string; ownership_revision: string }
type Draft = { mode: Takeover['mode']; coverage?: Takeover['coverage'] }

function readPending(path: string, signal: AbortSignal) {
  return request(path, { signal }, z.object({ pending: takeoverSchema.nullable() }))
}

export function useManagementTakeover(path: string, signal: AbortSignal) {
  const initial = useResourceRead(path, readPending, signal)
  const [saved, setSaved] = useState<Takeover | null>()
  return { initial, current: saved === undefined ? (initial.state === 'ready' ? initial.data.pending : null) : saved, setSaved }
}

export function needsTakeover(previous: Policy, next: Policy) {
  const allowsPower = (policy: Policy) => policy.mode === 'account' || policy.mode === 'platform'
  const allowsOther = (policy: Policy) => allowsPower(policy) || policy.coverage === 'power'
  return (!allowsPower(previous) && allowsPower(next)) || (!allowsOther(previous) && allowsOther(next))
}

export function requestTakeover(path: string, previous: Current, next: Draft, signal: AbortSignal) {
  return request(path, { method: 'POST', match: previous.revision, signal,
    body: JSON.stringify({ ...next, ownership_revision: previous.ownership_revision }),
  }, takeoverSchema)
}

export function reviewTakeover(path: string, id: string, decision: 'approve' | 'reject', signal: AbortSignal) {
  return request(path, { method: 'PATCH', signal, body: JSON.stringify({ id, decision }) }, takeoverSchema)
}
