import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'
import { localOperationPage } from '../delivery/api'
import { projectSummary } from './schema'

const context = {
  connector_status: z.enum(['online', 'offline', 'pending', 'revoked']),
  observed_at: time.optional(),
}
const page = z.object({ ...context, items: z.array(projectSummary).max(50), next: z.string().optional() })
const detail = projectSummary.extend({
  ...context,
  lifecycle_state: z.enum(['retired', 'reclaimed', 'data_reclaimed']).optional(),
  releases: localOperationPage,
})

export function readNativeProjects(path: string, signal: AbortSignal) {
  return request(path, { signal }, page)
}

export function readNativeProject(path: string, signal: AbortSignal) {
  return request(path, { signal }, detail)
}
