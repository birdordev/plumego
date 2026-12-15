import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { localOperation, localPlan, type LocalPlan } from './api'

const preflight = z.strictObject({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'ineligible', 'unavailable']),
  expires_at: time, plan: localPlan.optional(),
}).refine(({ status, plan }) => (status === 'ready') === Boolean(plan))

export type ConnectorPreflight = z.infer<typeof preflight>
export type PreflightRequest = { id: string; profile: string; generation: string }

export function defineConnectorPreflight<T extends { generation: string }>(segment: string, catalog: z.ZodType<Record<string, T>>,
  matches: (plan: LocalPlan['plan']) => boolean,
) {
  const response = preflight.refine(({ plan }) => !plan || matches(plan))
  const submitted = localOperation.refine(({ plan }) => matches(plan))
  const path = (connector: string) => connector + '/' + segment + '-preflights'
  return {
    targets: (connector: string, signal: AbortSignal) => request(connector + '/' + segment + '-targets', { signal }, catalog),
    preflight: (connector: string, input: PreflightRequest, signal: AbortSignal) =>
      request(path(connector), { method: 'POST', body: JSON.stringify(input), signal }, response),
    status: (connector: string, id: string, signal: AbortSignal) =>
      request(path(connector) + '/' + encodeURIComponent(id), { signal }, response),
    submit: (connector: string, id: string, sha256: string, signal: AbortSignal) =>
      request(path(connector) + '/' + encodeURIComponent(id) + '/submit', {
        method: 'POST', body: JSON.stringify({ sha256 }), signal,
      }, submitted),
  }
}
