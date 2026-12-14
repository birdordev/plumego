import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const domain = z.string().regex(/^[a-z0-9.-]+$/u).max(253)
const gatewayVersion = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u)
export const selfSignedCertificate = z.literal(true).optional()
export const managedTLSIngress = z.literal(true).optional()
export const gatewayACMEVerification = {
  issuer_origin: z.string().max(1024).regex(/^https:\/\/[a-zA-Z0-9.:[\]-]+$/u),
  challenge: z.enum(['http-01', 'dns-01']),
  dns_provider: z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/u).optional(),
  tls_ingress: managedTLSIngress,
  previous_account_version: gatewayVersion.optional(),
}

export function validGatewayACMEVerification({ challenge, dns_provider, previous_account_version, tls_ingress }:
  { challenge: string; dns_provider?: string; previous_account_version?: string; tls_ingress?: true }) {
  return (challenge === 'dns-01') === Boolean(dns_provider) && (!previous_account_version || tls_ingress === true)
}
const manifest = z.strictObject({
  expires_at: time,
  domain,
  gateway_version: gatewayVersion,
  leaf_sha256: digest,
  previous_leaf_sha256: digest.optional(),
  catalog_generation: digest.optional(),
  self_signed: selfSignedCertificate,
  tls_ingress: managedTLSIngress,
}).refine(({ leaf_sha256, previous_leaf_sha256 }) => leaf_sha256 !== previous_leaf_sha256)

const acmeManifest = z.strictObject({
  domain,
  gateway_version: gatewayVersion,
  ...gatewayACMEVerification,
  catalog_generation: digest.optional(),
}).refine(validGatewayACMEVerification)

export const selfSignedValidDays = z.number().int().min(1).max(90)
const selfSignedManifest = z.strictObject({
  domain, gateway_version: gatewayVersion, valid_days: selfSignedValidDays, catalog_generation: digest,
})

export const gatewaySelfSignedEvidence = z.strictObject({
  expires_at: time, domain, version: gatewayVersion, leaf_sha256: digest, chain_sha256: digest, self_signed: z.literal(true),
})

export function readGatewaySelfSignedManifest(raw: string | undefined) {
  if (!raw || raw.length > 1024) return undefined
  try {
    const result = selfSignedManifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export const gatewayACMEEvidence = z.strictObject({ expires_at: time, leaf_sha256: digest })

export function readGatewayCertificateManifest(raw: string | undefined) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function readGatewayACMEManifest(raw: string | undefined) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = acmeManifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
