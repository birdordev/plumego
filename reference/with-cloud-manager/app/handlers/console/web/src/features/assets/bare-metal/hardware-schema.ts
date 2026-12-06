import { z } from 'zod'
import { bareMetalMemorySchema } from './memory-schema'
import { bareMetalProcessorSchema } from './processor-schema'

const count = z.number().int().nonnegative().optional()
const storageCount = z.number().int().nonnegative().max(4096)
const networkCount = z.number().int().nonnegative().max(256)
const version = z.string().min(1).max(96)
const unsignedDecimal = z.string().regex(/^(0|[1-9][0-9]{0,19})$/)
const chassisCount = z.number().int().nonnegative().max(16)
const componentCount = z.number().int().nonnegative().max(512)
const componentHealth = z.object({
  reporting_chassis: chassisCount.min(1),
  count: componentCount,
  healthy: componentCount,
  warning: componentCount,
  critical: componentCount,
}).refine((group) => group.healthy + group.warning + group.critical <= group.count)
const temperatureHealth = componentHealth.safeExtend({
  unclassified: componentCount,
  measured: componentCount,
  max_celsius: z.number().int().min(-273).max(1000).optional(),
}).refine((group) => group.unclassified + group.count <= 512 && group.measured <= group.count &&
  (group.measured === 0) === (group.max_celsius === undefined))

export const bareMetalHardwareSchema = z.object({
  manufacturer: z.string().optional(),
  model: z.string().optional(),
  processor_count: count,
  core_count: count,
  logical_processor_count: count,
  processors: bareMetalProcessorSchema.optional(),
  memory_gib: z.number().nonnegative().optional(),
  memory: bareMetalMemorySchema.optional(),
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
  chassis_health: z.object({
    verified_chassis: chassisCount,
    unverified_chassis: chassisCount,
    fans: componentHealth.optional(),
    power_supplies: componentHealth.optional(),
    temperature_sensors: temperatureHealth.optional(),
  }).refine((chassis) => {
    const total = chassis.verified_chassis + chassis.unverified_chassis
    return total > 0 && total <= 16 &&
      (chassis.fans?.reporting_chassis ?? 0) <= chassis.verified_chassis &&
      (chassis.power_supplies?.reporting_chassis ?? 0) <= chassis.verified_chassis &&
      (chassis.temperature_sensors?.reporting_chassis ?? 0) <= chassis.verified_chassis
  }).optional(),
})

export type BareMetalHardware = z.infer<typeof bareMetalHardwareSchema>
