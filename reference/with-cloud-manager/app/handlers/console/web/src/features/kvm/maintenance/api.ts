import { z } from 'zod'
import { revision, time } from '../../../shared/api/fields'
import { request } from '../../session/client'

const count = z.int().nonnegative()
const readiness = z.object({
  host_revision: revision, host_generation: revision, draining: z.boolean(), fence_state: z.string(),
  checked_at: time, empty_inventory_at: time.optional(), ready: z.boolean(),
  active_vms: count, open_placements: count, live_migrations: count, cold_migrations: count,
  evacuation_cleanup: count, volume_cleanups: count,
  active_maintenance_id: z.string().optional(),
  boot_observed: z.boolean().optional(), reboot_required: z.boolean().optional(), reboot_armed: z.boolean().optional(), reboot_observed: z.boolean().optional(),
})

const windowReceipt = z.object({
  id: z.string(), started_by: z.string(), started_at: time, started_revision: revision,
  started_generation: revision, start_empty_inventory_at: time, finished_by: z.string().optional(),
  finished_at: time.optional(), finished_revision: revision.optional(), finished_generation: revision.optional(),
  finish_empty_inventory_at: time.optional(),
})

export function readMaintenance(target: string, signal: AbortSignal) {
  return request(target + '/maintenance-readiness', { signal }, readiness)
}

export function readMaintenanceWindow(target: string, signal: AbortSignal) {
  return request(target, { signal }, windowReceipt)
}

export function maintenanceWindowPath(target: string, id: string) {
  return target + '/maintenance-windows/' + encodeURIComponent(id)
}

export function startMaintenanceWindow(target: string, id: string, match: number, requireReboot: boolean, signal: AbortSignal) {
  const input = requireReboot ? { id, require_reboot: true } : { id }
  return request(target + '/maintenance-windows', { method: 'POST', match, body: JSON.stringify(input), signal }, windowReceipt)
}

export function finishMaintenanceWindow(target: string, id: string, match: number, signal: AbortSignal) {
  return request(maintenanceWindowPath(target, id) + '/finish', { method: 'POST', match, signal }, windowReceipt)
}
