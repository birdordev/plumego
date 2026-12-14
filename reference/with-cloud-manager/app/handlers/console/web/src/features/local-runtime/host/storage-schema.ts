import { z } from 'zod'
import { localPlan } from '../delivery/api'

const size = z.number().int().min(0).max(Number.MAX_SAFE_INTEGER)
const name = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const number = z.string().regex(/^[0-9]{1,10}:[0-9]{1,10}$/u)
const partition = z.object({ name, number, size_bytes: size, read_only: z.boolean() })
const disk = partition.omit({ name: true }).extend({
  logical_block_size: size.min(1).max(2 ** 20).optional(),
  removable: z.boolean().optional(),
  partition: z.boolean(),
  partitions: z.array(partition).max(32).optional(),
  partial: z.boolean().optional(),
})

const mountPlan = localPlan.refine((plan) => plan.kind === 'site-mount').optional()
const mount = z.discriminatedUnion('state', [
  z.object({ state: z.literal('mounted'), filesystem: name, number, device: name.optional(), read_only: z.boolean(), plan: mountPlan }),
  z.object({ state: z.literal('absent'), plan: mountPlan }),
  z.object({ state: z.literal('unavailable'), plan: z.never().optional() }),
])

export const hostStorage = z.object({
  devices: z.record(name, disk.nullable()).refine((items) => Object.keys(items).length <= 8),
  mounts: z.record(name, mount).refine((items) => Object.keys(items).length <= 8),
})
