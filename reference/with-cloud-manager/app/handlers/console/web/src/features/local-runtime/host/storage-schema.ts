import { z } from 'zod'
import { localPlan } from '../delivery/api'
import { isLVMGrowth, isLVMMembership, isPartitionGrowth } from '../delivery/mount-growth'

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

const mountPlan = localPlan.refine(({ kind, action }) => kind === 'site-mount' && (action === 'mount' || action === 'unmount')).optional()
const bootMount = {
  boot: z.enum(['enabled', 'disabled', 'unavailable']).optional(),
  boot_plan: localPlan.refine(({ kind, action }) => kind === 'site-mount' &&
    (action === 'enable-mount-at-boot' || action === 'disable-mount-at-boot')).optional(),
}
const growthMount = {
  growth: z.enum(['ready', 'full', 'unavailable']).optional(),
  growth_plan: localPlan.refine(({ kind, action }) => kind === 'site-mount' && (action === 'grow-filesystem' || isLVMGrowth(action) || isPartitionGrowth(action))).optional(),
}
const membershipMount = {
  membership: z.enum(['uninitialized', 'attached', 'detached', 'unavailable']).optional(),
  membership_plan: localPlan.refine(({ kind, action }) => kind === 'site-mount' && isLVMMembership(action)).optional(),
}
const mount = z.discriminatedUnion('state', [
  z.object({ ...bootMount, ...growthMount, ...membershipMount, state: z.literal('mounted'), filesystem: name, number, device: name.optional(), read_only: z.boolean(), plan: mountPlan }),
  z.object({ ...bootMount, ...growthMount, ...membershipMount, state: z.literal('absent'), plan: mountPlan }),
  z.object({ ...bootMount, ...growthMount, ...membershipMount, state: z.literal('unavailable'), plan: z.never().optional() }),
]).refine(({ boot, boot_plan }) => {
  if (boot === 'enabled') return boot_plan?.action === 'disable-mount-at-boot'
  if (boot === 'disabled') return boot_plan?.action === 'enable-mount-at-boot'
  return boot_plan === undefined
}).refine((mount) => {
  const plan = mount.growth_plan
  if (mount.growth !== 'ready') return plan === undefined
  const writable = mount.state === 'mounted' && mount.filesystem === 'ext4' && !mount.read_only
  if (plan?.action === 'grow-partition') return mount.state === 'absent'
  if (plan?.action === 'grow-partition-online' || plan?.action === 'refresh-partition-capacity') return mount.state === 'absent' || writable
  if (plan?.action === 'grow-physical-volume') return writable
  return (plan?.action === 'grow-filesystem' || plan?.action === 'grow-logical-volume') && writable && plan.source === mount.number
}).refine((mount) => {
  const plan = mount.membership_plan
  if (!plan) return true
  return mount.state === 'mounted' && mount.filesystem === 'ext4' && !mount.read_only &&
    (plan.action === 'initialize-physical-volume' && mount.membership === 'uninitialized' ||
      plan.action === 'attach-physical-volume' && mount.membership === 'detached' ||
      plan.action === 'detach-physical-volume' && mount.membership === 'attached')
})

const volumeGroup = z.object({
  state: z.enum(['absent', 'present', 'in-use', 'unavailable']),
  plan: localPlan.optional(),
}).refine(({ state, plan }) => !plan || plan.kind === 'site-mount' &&
  (plan.action === 'create-volume-group' && state === 'absent' ||
    plan.action === 'retire-volume-group' && state === 'present'))

export const hostStorage = z.object({
  devices: z.record(name, disk.nullable()).refine((items) => Object.keys(items).length <= 8),
  volume_groups: z.record(name, volumeGroup).refine((items) => Object.keys(items).length <= 8 &&
    Object.entries(items).every(([alias, group]) => !group.plan || group.plan.target === alias)).optional(),
  mounts: z.record(name, mount).refine((items) => Object.keys(items).length <= 8),
})
