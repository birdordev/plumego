import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

export const diagnosticSource = z.enum(['connector', 'host', 'fleet', 'container', 'pod', 'website', 'certificate', 'protection', 'archive', 'operation', 'alert'])
const event = z.object({
  at: time,
  source: diagnosticSource,
  id: z.string().min(1).max(1024),
  subject: z.string().min(1).max(512),
  context: z.string().max(512),
  code: z.string().min(1).max(128),
  state: z.string().max(128),
})
const page = z.object({
  as_of: time,
  connector_status: z.enum(['online', 'offline', 'pending', 'revoked']),
  items: z.array(event).max(50),
  next: z.string().min(1).max(2048).optional(),
})

export type DiagnosticSource = z.infer<typeof diagnosticSource>
export type DiagnosticEvent = z.infer<typeof event>

export function loadDiagnostics(url: string, signal: AbortSignal) {
  return request(url, { signal }, page)
}
