import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { hostProcesses } from './process-schema'
import { hostStorage } from './storage-schema'
import { hostServiceControls } from './service-schema'

const gauge = z.number().int().nonnegative()
const ratio = gauge.max(10_000)
const pressureWindows = z.object({
  ten_second_bps: ratio, sixty_second_bps: ratio, three_hundred_second_bps: ratio,
})
const pressure = z.object({ some: pressureWindows.optional(), full: pressureWindows.optional() })
export const hostServiceState = z.enum([
  'active', 'inactive', 'failed', 'activating', 'deactivating', 'reloading',
  'maintenance', 'refreshing', 'unavailable', 'unknown',
])
export type HostServiceState = z.infer<typeof hostServiceState>

export const hostDetails = z.object({
  load: z.object({ one_milli: gauge, five_milli: gauge, fifteen_milli: gauge }).optional(),
  tasks: z.object({ runnable: gauge, total: gauge.positive() }).optional(),
  processes: hostProcesses.optional(),
  storage: hostStorage.optional(),
  pressure: z.object({
    cpu: pressure.pick({ some: true }).extend({ full: z.never().optional() }).optional(),
    memory: pressure.optional(), io: pressure.optional(),
  }).optional(),
  swap: z.object({ used_bytes: gauge, total_bytes: gauge }).optional(),
  disks: z.record(z.string(), z.object({
    read_bytes_per_second: gauge, write_bytes_per_second: gauge,
    read_ops_per_second: gauge.optional(), write_ops_per_second: gauge.optional(),
    read_latency_us: gauge.optional(), write_latency_us: gauge.optional(), busy_bps: ratio.optional(),
  }).nullable()).optional(),
  interfaces: z.record(z.string(), z.object({
    receive_bytes_per_second: gauge, transmit_bytes_per_second: gauge,
    receive_drops_per_second: gauge, transmit_drops_per_second: gauge,
    receive_packets_per_second: gauge.optional(), transmit_packets_per_second: gauge.optional(),
    receive_errors_per_second: gauge.optional(), transmit_errors_per_second: gauge.optional(),
  }).nullable()).optional(),
  filesystems: z.record(z.string(), z.object({
    used_bytes: gauge, available_bytes: gauge, total_bytes: gauge, used_inodes: gauge, total_inodes: gauge,
  }).nullable()).optional(),
  services: z.record(z.string(), hostServiceState).optional(),
  service_restarts: z.record(z.string(), gauge.max(0xffffffff)).optional(),
  service_controls: hostServiceControls.optional(),
})
export type HostDetails = z.infer<typeof hostDetails>

const numericPoint = z.object({ at: time, value: gauge, samples: gauge.positive() })
const statePoint = z.object({ at: time, state: hostServiceState, samples: gauge.positive(), failed_samples: gauge.optional(),
  state_counts: z.partialRecord(hostServiceState, gauge.positive()).optional() })
export const hostMetricSeries = z.object({
  metric: z.string(), entity: z.string().optional(), step_seconds: gauge.positive(),
  items: z.array(z.union([numericPoint, statePoint])).max(350),
})
export type HostMetricItem = z.infer<typeof hostMetricSeries>['items'][number]
