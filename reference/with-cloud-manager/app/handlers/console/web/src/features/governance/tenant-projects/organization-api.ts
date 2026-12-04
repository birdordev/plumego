import { z } from 'zod'
import { request } from '@/features/session/client'
import { identifier, optionalOrganization } from './api'

export const organizationInput = z.object({
  name: z.string().trim().refine((value) => value !== '' && Array.from(value).length <= 128 && !/\p{Cc}/u.test(value)),
  parent: optionalOrganization,
  active: z.boolean(),
})
const organization = organizationInput.extend({
  id: identifier, parent: identifier.optional(), revision: z.string().regex(/^[1-9][0-9]{0,18}$/),
})
const directory = z.object({ items: z.array(organization).max(100), next: identifier.optional() })

export type TenantOrganization = z.infer<typeof organization>

export function readOrganizations(target: string, signal: AbortSignal) {
  return request(target, { signal }, directory)
}

export function setOrganization(target: string, id: string, input: z.infer<typeof organizationInput>, match: string, signal: AbortSignal) {
  return request(target + '/' + encodeURIComponent(id), { method: 'PUT', body: JSON.stringify(input), match, signal }, organization)
}
