import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { localOperation, localPlan } from '../api'
import { readGatewayRetirement } from '../gateway-retirement'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().min(1).max(128)
const target = z.strictObject({
  name, version: name, generation: digest, application: name, release: name,
  domains: z.array(z.string().min(1).max(253)).min(1).max(24),
  reclaim_runtime: z.boolean(),
  min_protect_until: time.optional(),
  recovery_points: z.array(z.strictObject({ id: name, sha256: digest, window_end: time })).min(1).max(16),
})
const catalog = z.record(z.string().max(257), target)
const preflight = z.strictObject({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'ineligible', 'unavailable']),
  expires_at: time, plan: localPlan.optional(),
}).refine(({ status, plan }) => (status === 'ready') === Boolean(plan) &&
  (!plan || plan.kind === 'site-gateway' && plan.action === 'retire' &&
    Boolean(readGatewayRetirement(plan.manifest)?.catalog_generation)))

export type RetirementCatalog = z.infer<typeof catalog>
export type RetirementPreflight = z.infer<typeof preflight>
export type RetirementRequest = {
  id: string
  profile: string
  generation: string
  recovery_point: string
  recovery_sha256: string
  protect_until: string
}

export function readRetirementTargets(connector: string, signal: AbortSignal) {
  return request(connector + '/retirement-targets', { signal }, catalog)
}

export function requestRetirementPreflight(connector: string, input: RetirementRequest, signal: AbortSignal) {
  return request(connector + '/retirement-preflights', { method: 'POST', body: JSON.stringify(input), signal }, preflight)
}

export function readRetirementPreflight(connector: string, id: string, signal: AbortSignal) {
  return request(connector + '/retirement-preflights/' + encodeURIComponent(id), { signal }, preflight)
}

export function submitRetirementPreflight(connector: string, id: string, sha256: string, signal: AbortSignal) {
  return request(connector + '/retirement-preflights/' + encodeURIComponent(id) + '/submit', {
    method: 'POST', body: JSON.stringify({ sha256 }), signal,
  }, localOperation)
}
