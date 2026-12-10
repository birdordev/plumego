import { z } from 'zod'
import { request } from '@/features/session/client'
import { revision, time } from '@/shared/api/fields'

export const groupID = z.string().regex(/^[a-z0-9][a-z0-9-]{0,62}$/)
const rules = z.array(z.string()).min(1).max(48)
const group = z.object({ id: groupID, revision, enabled: z.boolean(), rules, updated_at: time })
const list = z.object({ items: z.array(group.extend({ active_receivers: z.number().int().nonnegative() })).max(64) })
export type NotificationGroup = z.infer<typeof group>

export function readGroups(path: string, signal: AbortSignal) {
  return request(path, { signal }, list)
}

export function saveGroup(path: string, id: string, after: number, enabled: boolean, selected: string[]) {
  const body = JSON.stringify({ after, enabled, rules: rules.parse(selected) })
  return request(path + '/' + groupID.parse(id), { method: 'PUT', body }, group)
}
