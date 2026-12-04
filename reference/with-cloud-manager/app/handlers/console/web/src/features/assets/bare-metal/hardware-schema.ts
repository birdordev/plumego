import { z } from 'zod'

const count = z.number().int().nonnegative().optional()
const storageCount = z.number().int().nonnegative().max(4096)
const networkCount = z.number().int().nonnegative().max(256)
const version = z.string().min(1).max(96)
const unsignedDecimal = z.string().regex(/^(0|[1-9][0-9]{0,19})$/)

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
    raw_capacity_bytes: unsignedDecimal.optional(),
  }).optional(),
  network: z.object({
    interface_count: networkCount,
    link_up: networkCount,
    link_down: networkCount,
    no_link: networkCount,
    disabled: networkCount,
    unknown: networkCount,
    link_up_speed_mbps: unsignedDecimal.optional(),
  }).optional(),
  firmware: z.object({
    redfish_version: version.optional(),
    bios_version: version.optional(),
    bmc_firmware_versions: z.array(version).max(8).optional(),
  }).optional(),
})

export type BareMetalHardware = z.infer<typeof bareMetalHardwareSchema>
