import { z } from 'zod'
import { time } from '@/shared/api/fields'

const gauge = z.number().int().nonnegative()
export const hostServiceState = z.enum([
  'active', 'inactive', 'failed', 'activating', 'deactivating', 'reloading',
  'maintenance', 'refreshing', 'unavailable', 'unknown',
])
export type HostServiceState = z.infer<typeof hostServiceState>

export const hostDetails = z.object({
  load: z.object({ one_milli: gauge, five_milli: gauge, fifteen_milli: gauge }).optional(),
  swap: z.object({ used_bytes: gauge, total_bytes: gauge }).optional(),
  disks: z.record(z.string(), z.object({ read_bytes_per_second: gauge, write_bytes_per_second: gauge }).nullable()).optional(),
  interfaces: z.record(z.string(), z.object({
    receive_bytes_per_second: gauge, transmit_bytes_per_second: gauge,
    receive_drops_per_second: gauge, transmit_drops_per_second: gauge,
  }).nullable()).optional(),
  filesystems: z.record(z.string(), z.object({
    used_bytes: gauge, available_bytes: gauge, total_bytes: gauge, used_inodes: gauge, total_inodes: gauge,
  }).nullable()).optional(),
  services: z.record(z.string(), hostServiceState).optional(),
})
export type HostDetails = z.infer<typeof hostDetails>

const numericPoint = z.object({ at: time, value: gauge, samples: gauge.positive() })
const statePoint = z.object({ at: time, state: hostServiceState, samples: gauge.positive(), failed_samples: gauge.optional() })
export const hostMetricSeries = z.object({
  metric: z.string(), entity: z.string().optional(), step_seconds: gauge.positive(),
  items: z.array(z.union([numericPoint, statePoint])).max(350),
})
export type HostMetricItem = z.infer<typeof hostMetricSeries>['items'][number]
