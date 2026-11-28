import { z } from 'zod'
import { time } from '../../../../shared/api/fields'
import { request } from '../../../session/client'

const revision = z.string().regex(/^(0|[1-9][0-9]{0,18})$/)
export const powers = z.enum(['unset', 'running', 'stopped'])
export const maximumAge = z.int().min(60).max(604800)
const availability = z.enum(['current', 'removed', 'access_unavailable', 'missing_candidate', 'stale'])
const assessment = z.enum(['unconfigured', 'scope_changed', 'removed', 'access_unavailable',
  'missing_candidate', 'stale', 'awaiting_observation', 'unknown_power', 'aligned', 'drifted'])
const report = z.object({
  ownership_revision: revision,
  desired: z.object({ state: powers, max_age_seconds: maximumAge, revision, modified_at: time.optional() }),
  observed: z.object({
    provider: z.string(),
    provider_status: z.string(),
    state: z.enum(['running', 'stopped']).optional(),
    source: z.enum(['inventory_snapshot', 'operation_readback']),
    availability,
    observed_at: time,
  }),
  assessment,
})

export type PowerReport = z.infer<typeof report>

export function readDesiredPower(target: string, signal: AbortSignal) {
  return request(target, { signal }, report)
}

export function setDesiredPower(target: string, previous: PowerReport, state: z.infer<typeof powers>, age: number, signal: AbortSignal) {
  return request(target, { method: 'PUT', match: previous.desired.revision, signal,
    body: JSON.stringify({ state, max_age_seconds: age, ownership_revision: previous.ownership_revision }),
  }, report)
}
