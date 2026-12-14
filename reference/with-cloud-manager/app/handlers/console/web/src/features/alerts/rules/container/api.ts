import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { ruleSourceLabel } from '../api'

const project = z.string().regex(ruleSourceLabel)
const group = z.union([z.enum(['_all', '_standalone']), project])
const settings = z.object({
  enabled: z.boolean(),
  minimum_containers: z.number().int().min(1).max(128),
  duration_minutes: z.number().int().min(1).max(60),
})
const rule = settings.extend({ group, revision: z.string().regex(/^[1-9][0-9]{0,18}$/u), updated_at: time })
const page = z.object({ items: z.array(rule).max(130), projects: z.array(project).max(128) })

export type ContainerThresholdRule = z.infer<typeof rule>
export type ContainerThresholdPage = z.infer<typeof page>

export function readContainerThresholds(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}

export function saveContainerThreshold(target: string, name: string, after: string, values: z.infer<typeof settings>) {
  return request(target + '/' + encodeURIComponent(group.parse(name)), {
    method: 'PUT', match: after, body: JSON.stringify(settings.parse(values)),
  }, rule)
}

export function deleteContainerThreshold(target: string, current: ContainerThresholdRule) {
  return request(target + '/' + encodeURIComponent(current.group), { method: 'DELETE', match: current.revision },
    z.object({ group }))
}
