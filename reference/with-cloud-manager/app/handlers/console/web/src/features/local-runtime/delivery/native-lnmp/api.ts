import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { localOperation, localPlan } from '../api'
import { nativeLNMPManifest, readNativeLNMPApproval } from '../native-lnmp'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const action = z.enum(['deploy', 'rollback'])
const target = z.strictObject({
  site: z.string().min(1).max(40),
  version: z.string().min(1).max(128),
  generation: digest,
  plan: nativeLNMPManifest,
  actions: z.array(action).min(1).max(2),
})
const catalog = z.record(digest, target)
const preflight = z.strictObject({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'ineligible', 'unavailable']),
  expires_at: time, plan: localPlan.optional(),
}).refine(({ status, plan }) => (status === 'ready') === Boolean(plan) &&
  (!plan || plan.kind === 'site-native-lnmp-release' && Boolean(readNativeLNMPApproval(plan.manifest)?.catalog_generation)))

export type NativeLNMPCatalog = z.infer<typeof catalog>
export type NativeLNMPPreflight = z.infer<typeof preflight>
export type NativeLNMPAction = z.infer<typeof action>
export type NativeLNMPRequest = { id: string; profile: string; generation: string; action: NativeLNMPAction }

export function readNativeLNMPTargets(connector: string, signal: AbortSignal) {
  return request(connector + '/native-lnmp-targets', { signal }, catalog)
}

export function requestNativeLNMPPreflight(connector: string, input: NativeLNMPRequest, signal: AbortSignal) {
  return request(connector + '/native-lnmp-preflights', { method: 'POST', body: JSON.stringify(input), signal }, preflight)
}

export function readNativeLNMPPreflight(connector: string, id: string, signal: AbortSignal) {
  return request(connector + '/native-lnmp-preflights/' + encodeURIComponent(id), { signal }, preflight)
}

export function submitNativeLNMPPreflight(connector: string, id: string, sha256: string, signal: AbortSignal) {
  return request(connector + '/native-lnmp-preflights/' + encodeURIComponent(id) + '/submit', {
    method: 'POST', body: JSON.stringify({ sha256 }), signal,
  }, localOperation)
}
