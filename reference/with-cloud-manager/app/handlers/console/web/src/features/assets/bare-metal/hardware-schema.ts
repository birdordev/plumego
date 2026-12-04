import { z } from 'zod'

const count = z.number().int().nonnegative().optional()
const storageCount = z.number().int().nonnegative().max(4096)

export const bareMetalHardwareSchema = z.object({
  manufacturer: z.string().optional(),
  model: z.string().optional(),
  processor_count: count,
  core_count: count,
  logical_processor_count: count,
  memory_gib: z.number().nonnegative().optional(),
  health: z.enum(['ok', 'warning', 'critical']).optional(),
  storage: z.object({
    subsystem_count: storageCount,
    drive_count: storageCount,
    healthy_drives: storageCount,
    warning_drives: storageCount,
    critical_drives: storageCount,
    raw_capacity_bytes: z.string().regex(/^(0|[1-9][0-9]{0,19})$/).optional(),
  }).optional(),
})

export type BareMetalHardware = z.infer<typeof bareMetalHardwareSchema>
