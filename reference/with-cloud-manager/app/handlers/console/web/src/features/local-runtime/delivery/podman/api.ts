import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { localOperation, localPlan } from '../api'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const names = z.array(name).max(32).optional()
const catalog = z.record(name.max(64), z.strictObject({
  generation: digest, images: names, networks: names, volumes: names,
}))
const preflight = z.strictObject({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'ineligible', 'unavailable']),
  expires_at: time, plan: localPlan.optional(),
}).refine(({ status, plan }) => (status === 'ready') === Boolean(plan) && (!plan || plan.kind === 'site-podman-resource'))

export type PodmanCatalog = z.infer<typeof catalog>
export type PodmanPreflight = z.infer<typeof preflight>
export type PodmanRequest = { id: string; profile: string; generation: string; action: string; resource: string }

export function readPodmanCatalog(connector: string, signal: AbortSignal) {
  return request(connector + '/podman-targets', { signal }, catalog)
}

export function requestPodmanPreflight(connector: string, input: PodmanRequest, signal: AbortSignal) {
  return request(connector + '/podman-preflights', { method: 'POST', body: JSON.stringify(input), signal }, preflight)
}

export function readPodmanPreflight(connector: string, id: string, signal: AbortSignal) {
  return request(connector + '/podman-preflights/' + encodeURIComponent(id), { signal }, preflight)
}

export function submitPodmanPreflight(connector: string, id: string, sha256: string, signal: AbortSignal) {
  return request(connector + '/podman-preflights/' + encodeURIComponent(id) + '/submit', {
    method: 'POST', body: JSON.stringify({ sha256 }), signal,
  }, localOperation)
}
