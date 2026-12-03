import { z } from 'zod'
import { request } from '../../session/client'

const path = '/tag-assignment'
export const maxTagAssignmentRules = 128
const encoder = new TextEncoder()
const boundedText = (minimum: number, maximum: number) => z.string().refine((value) => {
  const size = encoder.encode(value).length
  return size >= minimum && size <= maximum && !/\p{Cc}/u.test(value)
})

const storedRule = z.object({ key: z.string(), value: z.string(), target_project: z.string() })

export const tagAssignmentRule = storedRule.extend({
  key: boundedText(1, 128), value: boundedText(0, 256), target_project: boundedText(1, 256),
})

const policy = z.object({
  revision: z.string().regex(/^(0|[1-9][0-9]{0,18})$/),
  account_revision: z.string().regex(/^[1-9][0-9]{0,18}$/),
  rules: z.array(storedRule),
})

export type Rule = z.infer<typeof tagAssignmentRule>
export type Policy = z.infer<typeof policy>

export function readTagAssignment(target: string, signal: AbortSignal) {
  return request(target + path, { signal }, policy)
}

export function replaceTagAssignment(target: string, current: Policy, rules: Rule[], signal: AbortSignal) {
  return request(target + path, { method: 'PUT', match: current.revision,
    body: JSON.stringify({ account_revision: current.account_revision, rules }), signal }, policy)
}
