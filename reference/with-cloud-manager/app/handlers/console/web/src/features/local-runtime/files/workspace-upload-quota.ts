import { z } from 'zod'
import { request } from '@/features/session/client'

const count = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)
const workspaceUploadQuota = z.strictObject({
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
  return request(target, { signal }, workspaceUploadQuota)
}

export function changeWorkspaceUploadQuota(target: string, change: UploadQuotaChange) {
  return request(target, { method: 'PUT', body: JSON.stringify(change) }, workspaceUploadQuota)
}
