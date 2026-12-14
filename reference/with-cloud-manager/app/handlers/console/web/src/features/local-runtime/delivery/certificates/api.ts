import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { defineConnectorPreflight } from '../connector-preflight-api'
import {
  gatewayACMEVerification, managedTLSIngress, readGatewayACMEManifest, readGatewayCertificateManifest,
  readGatewaySelfSignedManifest, selfSignedCertificate, selfSignedValidDays, validGatewayACMEVerification,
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
type CertificateCatalog = Record<string, z.infer<typeof target> & Pick<z.infer<typeof bindingTarget>, 'self_signed'> & { previous_account_version?: string }>
export type CertificateMode = 'bind' | 'automate'

function certificateAPI(mode: CertificateMode, segment: string, targets: z.ZodType<CertificateCatalog>) {
  const manifest = mode === 'automate' ? readGatewayACMEManifest : readGatewayCertificateManifest
  return defineConnectorPreflight(segment, targets.refine((entries) => Object.keys(entries).length <= 24), (plan) =>
    plan.kind === 'site-certificate-bind' && plan.action === mode && Boolean(manifest(plan.manifest)?.catalog_generation))
}

export const selfSignedCertificatePreflightAPI = defineConnectorPreflight('certificate-self-signed',
  z.record(digest, target.extend({ valid_days: selfSignedValidDays })).refine((entries) => Object.keys(entries).length <= 24),
  (plan) => plan.kind === 'site-certificate-bind' && plan.action === 'generate' && Boolean(readGatewaySelfSignedManifest(plan.manifest)))

export const certificatePreflightAPI = {
  bind: certificateAPI('bind', 'certificate', bindingCatalog),
  automate: certificateAPI('automate', 'certificate-acme', acmeCatalog),
}
