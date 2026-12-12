import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { localOperation, localPlan } from '../api'
import { readGatewayCertificateManifest } from '../gateway-certificate'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const version = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u)
const target = z.strictObject({
  gateway: z.string().min(1).max(63), gateway_version: version, version, generation: digest,
  domain: z.string().regex(/^[a-z0-9.-]+$/u).max(253), expires_at: time, leaf_sha256: digest, chain_sha256: digest,
})
const catalog = z.record(digest, target).refine((targets) => Object.keys(targets).length <= 24)
const preflight = z.strictObject({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'ineligible', 'unavailable']),
  expires_at: time, plan: localPlan.optional(),
}).refine(({ status, plan }) => (status === 'ready') === Boolean(plan) &&
  (!plan || plan.kind === 'site-certificate-bind' && Boolean(readGatewayCertificateManifest(plan.manifest)?.catalog_generation)))

export type CertificateCatalog = z.infer<typeof catalog>
export type CertificatePreflight = z.infer<typeof preflight>
export type CertificateRequest = { id: string; profile: string; generation: string }

export function readCertificateTargets(connector: string, signal: AbortSignal) {
  return request(connector + '/certificate-targets', { signal }, catalog)
}

export function requestCertificatePreflight(connector: string, input: CertificateRequest, signal: AbortSignal) {
  return request(connector + '/certificate-preflights', { method: 'POST', body: JSON.stringify(input), signal }, preflight)
}

export function readCertificatePreflight(connector: string, id: string, signal: AbortSignal) {
  return request(connector + '/certificate-preflights/' + encodeURIComponent(id), { signal }, preflight)
}

export function submitCertificatePreflight(connector: string, id: string, sha256: string, signal: AbortSignal) {
  return request(connector + '/certificate-preflights/' + encodeURIComponent(id) + '/submit', {
    method: 'POST', body: JSON.stringify({ sha256 }), signal,
  }, localOperation)
}
