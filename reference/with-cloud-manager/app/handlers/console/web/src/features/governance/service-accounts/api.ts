import { z } from 'zod'
import { time } from '../../../shared/api/fields'
import { request } from '../../session/client'
import { memberPage, memberRole, projectMember } from '../members/api'

export const serviceAccountInput = z.object({
  principal: z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/),
  role: memberRole,
})

const credentialID = z.uuid()
const credential = z.object({
  id: credentialID, status: z.enum(['active', 'revoked', 'expired']),
  created_at: time, expires_at: time, revoked_at: time.optional(),
})
const credentialPage = z.object({ items: z.array(credential).max(100), next: credentialID.optional() })
export const maxCredentialTTL = 7_776_000
export const serviceCredentialInput = z.object({
  sha256: z.string().regex(/^[a-fA-F0-9]{64}$/),
  ttl_seconds: z.int().min(60).max(maxCredentialTTL),
  replaces: credentialID.optional(),
})

export type ServiceCredential = z.infer<typeof credential>

export function readServiceAccounts(target: string, signal: AbortSignal) {
  return request(target, { signal }, memberPage)
}

export function createServiceAccount(target: string, input: z.infer<typeof serviceAccountInput>, signal: AbortSignal) {
  return request(target, { method: 'POST', body: JSON.stringify(input), signal }, projectMember)
}

export function readServiceCredentials(target: string, signal: AbortSignal) {
  return request(target, { signal }, credentialPage)
}

export function issueServiceCredential(target: string, input: z.infer<typeof serviceCredentialInput>, signal: AbortSignal) {
  return request(target, { method: 'POST', body: JSON.stringify(input), signal }, credential)
}

export function revokeServiceCredential(target: string, id: string, signal: AbortSignal) {
  return request(target + '/' + id, { method: 'DELETE', signal }, credential)
}
