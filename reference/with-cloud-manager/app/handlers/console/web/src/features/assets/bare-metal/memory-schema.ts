import { z } from 'zod'

const count = z.int().min(0).max(256)
const coordinate = z.int().min(0).max(65535)
const fault = z.object({
  socket: coordinate, controller: coordinate, channel: coordinate, slot: coordinate,
  health: z.enum(['warning', 'critical']),
})

export const bareMetalMemorySchema = z.object({
  slots: count, installed: count, absent: count, unclassified: count,
  healthy: count, warning: count, critical: count, unknown_health: count,
  installed_mib: z.int().min(0).max(Number.MAX_SAFE_INTEGER).optional(),
  fault_locations: z.array(fault).max(256).optional(),
}).refine((m) => {
  const locations = m.fault_locations ?? []
  return m.slots === m.installed + m.absent + m.unclassified &&
    m.installed === m.healthy + m.warning + m.critical + m.unknown_health &&
    (m.installed_mib === undefined || (m.unclassified === 0 && (m.installed_mib === 0) === (m.installed === 0))) &&
    locations.filter((location) => location.health === 'warning').length <= m.warning &&
    locations.filter((location) => location.health === 'critical').length <= m.critical &&
    new Set(locations.map((location) => `${location.socket}/${location.controller}/${location.channel}/${location.slot}`)).size === locations.length
})

export type BareMetalMemory = z.infer<typeof bareMetalMemorySchema>
export type BareMetalMemoryFault = z.infer<typeof fault>
