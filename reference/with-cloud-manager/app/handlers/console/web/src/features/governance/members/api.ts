import { z } from 'zod'
import { request } from '@/features/session/client'

export const principalID = z.string().min(1).max(256).refine((id) =>
  id !== '.' && id !== '..' && !/[/\\\p{Cc}]/u.test(id) && new TextEncoder().encode(id).length <= 256)
export const memberRole = z.enum(['viewer', 'operator', 'approver', 'admin'])
const memberInput = z.object({ role: memberRole, active: z.boolean() })
export const projectMember = memberInput.extend({
  principal: principalID,
  kind: z.enum(['human', 'service']),
  principal_active: z.boolean(),
  revision: z.string().regex(/^[1-9][0-9]{0,18}$/),
})
export const memberPage = z.object({ items: z.array(projectMember).max(100), next: principalID.optional() })

export type ProjectMember = z.infer<typeof projectMember>

export function readMembers(target: string, signal: AbortSignal) {
  return request(target, { signal }, memberPage)
}

export function readMember(target: string, signal: AbortSignal) {
  return request(target, { signal }, projectMember)
}

export function saveMember(target: string, revision: string, input: z.infer<typeof memberInput>, signal: AbortSignal) {
  return request(target, { method: 'PUT', match: revision, body: JSON.stringify(input), signal }, projectMember)
}
