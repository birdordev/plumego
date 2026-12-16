import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

const site = z.object({
  domain: z.string().min(1).max(253),
  tls: z.enum(['valid', 'expires_soon', 'unavailable']),
  expires_at: time.optional(),
  certificate_sha256: z.string().regex(/^[a-f0-9]{64}$/u).optional(),
  http_status: z.number().int().min(100).max(999).optional(),
})

const observation = z.object({
  source: z.string().min(1).max(40),
  gateway: z.string().optional(),
  version: z.string().optional(),
  state: z.enum(['current', 'unavailable', 'stale', 'ended']),
  minimum_hours: z.number().int().min(1).max(2160),
  last_attempt: time,
  checked_at: time.optional(),
  sites: z.array(site).max(24),
})

export function readWebsiteCertificates(endpoint: string, signal: AbortSignal) {
  return request(endpoint, { signal }, z.array(observation).max(8))
}

const change = observation.pick({ source: true, gateway: true, version: true, minimum_hours: true, sites: true })
  .extend({ observed_at: time, available: z.boolean() })

export type CertificateChange = z.infer<typeof change>

export function readCertificateHistory(endpoint: string, signal: AbortSignal) {
  return request(endpoint, { signal }, z.array(change).max(64))
}
