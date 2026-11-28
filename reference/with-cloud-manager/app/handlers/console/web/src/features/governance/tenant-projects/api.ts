import { z } from 'zod'
import { time } from '../../../shared/api/fields'
import { request } from '../../session/client'
import { memberRole } from '../members/api'

export const identifier = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/)
const sequence = z.string().regex(/^[1-9][0-9]{0,18}$/)
export const optionalOrganization = identifier.or(z.literal(''))
const assignment = z.object({
  id: z.string().min(1), organization: identifier.optional(), organization_revision: sequence.or(z.literal('0')),
})
const project = assignment.extend({ role: memberRole.optional() })
const page = z.object({ items: z.array(project).max(100), next: z.string().min(1).optional() })

export const tenantProjectInput = z.object({ id: identifier, initial_admin: identifier, organization: optionalOrganization })
const receipt = tenantProjectInput.extend({ organization: identifier.optional(), created: z.boolean() })
const event = z.object({
  id: sequence, action: z.enum(['set-tenant-administrator', 'create-project', 'set-organization', 'assign-project-organization']), subject_id: z.string(),
  principal: z.string(), actor: z.string().optional(), revision: sequence, active: z.boolean().optional(), occurred_at: time,
  organization: identifier.optional(), organization_parent: identifier.optional(), organization_name: z.string().optional(),
})
const audit = z.object({ items: z.array(event).max(100), next_after: sequence.optional() })

export type ProjectOrganization = z.infer<typeof assignment>
export type TenantAdministrationEvent = z.infer<typeof event>

export function readTenantProjects(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}

export function createTenantProject(target: string, input: z.infer<typeof tenantProjectInput>, signal: AbortSignal) {
  return request(target, { method: 'POST', body: JSON.stringify(input), signal }, receipt)
}

export function readTenantAudit(target: string, signal: AbortSignal) {
  return request(target, { signal }, audit)
}

export function setProjectOrganization(target: string, organization: string, match: string, signal: AbortSignal) {
  return request(target, { method: 'PUT', match, body: JSON.stringify({ organization }), signal }, assignment)
}
