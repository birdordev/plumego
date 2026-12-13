import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { alertPolicyID } from '../schema'

const rules = z.array(z.string()).min(1).max(48)
const windowStatus = z.enum(['active', 'scheduled', 'ended', 'cancelled'])
const window = z.object({
  id: alertPolicyID,
  rules,
  starts_at: time,
  ends_at: time,
  cancelled_at: time.optional(),
  status: windowStatus,
})
const list = z.object({ items: z.array(window).max(96) })

export type MaintenanceWindow = z.infer<typeof window>

export function readMaintenance(path: string, signal: AbortSignal) {
  return request(path, { signal }, list)
}

export function scheduleMaintenance(path: string, id: string, startsAt: string, endsAt: string, selection: string[]) {
  const body = JSON.stringify({ id: alertPolicyID.parse(id), starts_at: startsAt, ends_at: endsAt, rules: rules.parse(selection) })
  return request(path, { method: 'POST', body }, window)
}

export function cancelMaintenance(path: string, id: string) {
  return request(path + '/' + alertPolicyID.parse(id) + '/cancel', { method: 'POST' }, window)
}
