import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { localOperation, localPlan } from '../api'
import {
  gatewayACMEVerification, managedTLSIngress, readGatewayACMEManifest, readGatewayCertificateManifest,
  selfSignedCertificate, validGatewayACMEVerification,
} from '../gateway-certificate'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const version = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u)
const target = z.strictObject({
  gateway: z.string().min(1).max(63), gateway_version: version, version, generation: digest,
  domain: z.string().regex(/^[a-z0-9.-]+$/u).max(253),
})
const bindingTarget = target.extend({
  expires_at: time, leaf_sha256: digest, chain_sha256: digest,
  self_signed: selfSignedCertificate, tls_ingress: managedTLSIngress,
})
const bindingCatalog = z.record(digest, bindingTarget)
const acmeCatalog = z.record(digest, target.extend({ ...gatewayACMEVerification, artifact_sha256: digest }).refine(validGatewayACMEVerification))
const preflight = z.strictObject({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'ineligible', 'unavailable']),
  expires_at: time, plan: localPlan.optional(),
}).refine(({ status, plan }) => (status === 'ready') === Boolean(plan))

export type CertificateCatalog = Record<string, z.infer<typeof target> & Pick<z.infer<typeof bindingTarget>, 'self_signed'>>
export type CertificatePreflight = z.infer<typeof preflight>
export type CertificateRequest = { id: string; profile: string; generation: string }
export type CertificateMode = 'bind' | 'automate'

function certificateAPI(mode: CertificateMode, segment: string, targets: z.ZodType<CertificateCatalog>) {
  const catalog = targets.refine((entries) => Object.keys(entries).length <= 24)
  const manifest = mode === 'automate' ? readGatewayACMEManifest : readGatewayCertificateManifest
  const response = preflight.refine(({ plan }) => !plan ||
    plan.kind === 'site-certificate-bind' && plan.action === mode && Boolean(manifest(plan.manifest)?.catalog_generation))
  const path = (connector: string) => connector + '/' + segment + '-preflights'
  return {
    targets: (connector: string, signal: AbortSignal) => request(connector + '/' + segment + '-targets', { signal }, catalog),
    preflight: (connector: string, input: CertificateRequest, signal: AbortSignal) =>
      request(path(connector), { method: 'POST', body: JSON.stringify(input), signal }, response),
    status: (connector: string, id: string, signal: AbortSignal) =>
      request(path(connector) + '/' + encodeURIComponent(id), { signal }, response),
    submit: (connector: string, id: string, sha256: string, signal: AbortSignal) =>
      request(path(connector) + '/' + encodeURIComponent(id) + '/submit', {
        method: 'POST', body: JSON.stringify({ sha256 }), signal,
      }, localOperation),
  }
}

export const certificatePreflightAPI = {
  bind: certificateAPI('bind', 'certificate', bindingCatalog),
  automate: certificateAPI('automate', 'certificate-acme', acmeCatalog),
}
