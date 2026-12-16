import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'
import { localOperationPage } from '../delivery/api'
import { recoveryConnector, recoveryEntry, recoveryStatus } from '../recovery-ledger/api'
import { projectSummary } from './schema'

const context = {
  connector_status: z.enum(['online', 'offline', 'pending', 'revoked']),
  observed_at: time.optional(),
}
const page = z.object({ ...context, items: z.array(projectSummary).max(50), next: z.string().optional() })
const protection = z.strictObject({
  connector: recoveryConnector,
  backup: z.strictObject({ id: recoveryConnector, status: recoveryStatus, created_at: time }).optional(),
  restore: recoveryEntry.optional(),
  overdue_alert_id: z.string().min(1).optional(),
  alert_id: z.string().min(1).optional(),
})
export type ProjectProtectionSummary = z.infer<typeof protection>

const detail = projectSummary.extend({
  ...context,
  lifecycle_state: z.enum(['retired', 'reclaimed', 'data_reclaimed']).optional(),
  releases: localOperationPage,
  protection,
})

export function readNativeProjects(path: string, signal: AbortSignal) {
  return request(path, { signal }, page)
}

export function readNativeProject(path: string, signal: AbortSignal) {
  return request(path, { signal }, detail)
}
