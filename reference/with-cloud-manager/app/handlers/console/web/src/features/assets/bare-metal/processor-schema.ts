import { z } from 'zod'

const count = z.int().min(0).max(256)
const fault = z.object({
  socket: z.string().regex(/^[A-Za-z0-9][A-Za-z0-9 ._:/-]{0,63}$/),
  health: z.enum(['warning', 'critical']),
})

export const bareMetalProcessorSchema = z.object({
  members: count, installed: count, absent: count, other: count, unclassified: count,
  healthy: count, warning: count, critical: count, unknown_health: count,
  fault_sockets: z.array(fault).max(256).optional(),
}).refine((p) => {
  const faults = p.fault_sockets ?? []
  return p.members === p.installed + p.absent + p.other + p.unclassified &&
    p.installed === p.healthy + p.warning + p.critical + p.unknown_health &&
    faults.filter((item) => item.health === 'warning').length <= p.warning &&
    faults.filter((item) => item.health === 'critical').length <= p.critical &&
    faults.every((item, i) => i === 0 || faults[i - 1].socket < item.socket)
})

export type BareMetalProcessors = z.infer<typeof bareMetalProcessorSchema>
export type BareMetalProcessorFault = z.infer<typeof fault>
