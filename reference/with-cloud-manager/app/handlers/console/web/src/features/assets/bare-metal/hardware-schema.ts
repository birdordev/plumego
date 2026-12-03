import { z } from 'zod'

const count = z.number().int().nonnegative().optional()

export const bareMetalHardwareSchema = z.object({
  manufacturer: z.string().optional(),
  model: z.string().optional(),
  processor_count: count,
  core_count: count,
  logical_processor_count: count,
  memory_gib: z.number().nonnegative().optional(),
  health: z.enum(['ok', 'warning', 'critical']).optional(),
})

export type BareMetalHardware = z.infer<typeof bareMetalHardwareSchema>
