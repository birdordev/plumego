import { z } from 'zod'
import { request } from '@/features/session/client'

const count = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)
const usage = z.strictObject({
  queued: count, queue_limit: count, transferring: count, ready: count, submitted: count,
  expired: count, reclaimable: count, reclaimable_bytes: count,
})
const workspaceUploadQuota = z.strictObject({
  usage: usage.optional(),
  revision: count,
  session_limit: count,
  byte_limit: count,
  active: count,
  reserved_bytes: count,
  max_sessions: count,
  max_bytes: count,
}).refine((quota) => quota.session_limit <= quota.max_sessions && quota.byte_limit <= quota.max_bytes)

export type WorkspaceUploadQuota = z.infer<typeof workspaceUploadQuota>
type UploadQuotaChange = Pick<WorkspaceUploadQuota, 'revision' | 'session_limit' | 'byte_limit'>

export function readWorkspaceUploadQuota(target: string, signal: AbortSignal) {
  return request(target + '?details=1', { signal }, workspaceUploadQuota.refine((state) => {
    const u = state.usage
    return u && u.ready + u.transferring + u.submitted === state.active && u.reclaimable_bytes <= state.reserved_bytes
  }))
}

export function pruneWorkspaceUploads(target: string) {
  return request(target + '/prune', { method: 'POST' }, z.strictObject({ expired: count, terminal_parts: count }))
}

export function changeWorkspaceUploadQuota(target: string, change: UploadQuotaChange) {
  return request(target, { method: 'PUT', body: JSON.stringify(change) }, workspaceUploadQuota)
}
