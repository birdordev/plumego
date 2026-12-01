import { z } from 'zod'
import { revision, time } from '../../../shared/api/fields'
import { request } from '../../session/client'

const count = z.int().nonnegative()
const readiness = z.object({
  host_revision: revision, host_generation: revision, draining: z.boolean(), fence_state: z.string(),
  checked_at: time, empty_inventory_at: time.optional(), ready: z.boolean(),
  active_vms: count, open_placements: count, live_migrations: count, cold_migrations: count,
  evacuation_cleanup: count, volume_cleanups: count,
})

export function readMaintenance(target: string, signal: AbortSignal) {
  return request(target + '/maintenance-readiness', { signal }, readiness)
}
