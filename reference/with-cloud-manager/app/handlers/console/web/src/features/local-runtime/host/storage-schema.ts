import { z } from 'zod'
import { lvmUUID, readCrossPoolRestoreManifest, readThinPoolCreateManifest, readThinPoolGrowthManifest, readThinPoolRetireManifest, readThinSnapshotManifest, readThinSnapshotRetireManifest, readThinVolumeManifest, snapshotRetentionDeadline } from '../delivery/volume-group'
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

const thinVolume = z.object({
  state: z.enum(['ready', 'present', 'blocked', 'unavailable']),
  pool: name,
  size_bytes: size.min(1).multipleOf(128 * 1024),
  plan: localPlan.optional(),
}).refine(({ state, plan }) => state === 'ready'
  ? plan?.kind === 'site-mount' && plan.action === 'create-thin-volume'
  : !plan)

const missingPool = { uuid: z.never().optional(), data_bytes: z.never().optional(), metadata_bytes: z.never().optional() }
const thinPool = z.discriminatedUnion('state', [
  z.object({ ...missingPool, state: z.enum(['unavailable', 'retired']), plan: z.never().optional() }),
  z.object({ ...missingPool, state: z.literal('absent'), plan: localPlan.optional() }),
  z.object({
    state: z.enum(['ready', 'current', 'blocked', 'retire-blocked']),
    uuid: lvmUUID.optional(),
    data_bytes: size.min(1).multipleOf(128 * 1024),
    metadata_bytes: size.min(2 ** 21).max(15 * 2 ** 30).multipleOf(128 * 1024),
    plan: localPlan.optional(),
  }),
]).refine(({ state, plan }) => state === 'ready'
  ? plan?.kind === 'site-mount' && (plan.action === 'grow-thin-pool' || plan.action === 'retire-thin-pool')
  : !plan || state === 'absent' && plan.kind === 'site-mount' && plan.action === 'create-thin-pool')

const thinSnapshot = z.discriminatedUnion('state', [
  z.object({ state: z.literal('unavailable'), pool: name, origin: name, restore: z.literal(true).optional(),
    size_bytes: z.never().optional(), plan: z.never().optional() }),
  z.object({ state: z.enum(['ready', 'present', 'blocked']), pool: name, origin: name, restore: z.literal(true).optional(),
    size_bytes: size.min(1).multipleOf(128 * 1024), plan: localPlan.optional() }),
]).refine(({ state, plan, pool, origin, restore }) => pool !== origin && (state === 'ready'
  ? plan?.kind === 'site-mount' && plan.action === (restore ? 'restore-thin-snapshot' : 'create-thin-snapshot')
  : !plan))

const snapshotRetention = z.object({
  state: z.enum(['ready', 'protected', 'blocked', 'removed', 'unavailable']),
  uuid: lvmUUID,
  pool: name,
  retain_until: snapshotRetentionDeadline,
  size_bytes: size.min(1).multipleOf(128 * 1024).optional(),
  plan: localPlan.optional(),
}).refine(({ state, plan, size_bytes }) => {
  if (state === 'ready') return size_bytes !== undefined && plan?.kind === 'site-mount' && plan.action === 'retire-thin-snapshot'
  if (state === 'protected' || state === 'blocked') return !plan && size_bytes !== undefined
  return !plan && size_bytes === undefined
})

const crossPoolRestore = z.object({
  state: z.enum(['ready', 'complete', 'incomplete', 'blocked', 'unavailable']),
  source: name,
  source_group: name.optional(),
  source_pool: name,
  target_pool: name,
  size_bytes: size.min(1).multipleOf(128 * 1024).optional(),
  plan: localPlan.optional(),
}).refine(({ state, plan, size_bytes, source_pool, target_pool, source_group }) => {
  if (!source_group && source_pool === target_pool) return false
  if (state === 'ready') return size_bytes !== undefined && plan?.kind === 'site-mount' && plan.action === 'restore-thin-cross-pool'
  if (state === 'unavailable') return !plan && size_bytes === undefined
  return !plan && size_bytes !== undefined
})

const volumeGroup = z.object({
  state: z.enum(['absent', 'present', 'in-use', 'unavailable']),
  plan: localPlan.optional(),
  thin_pools: z.record(name, thinPool).refine((items) => Object.keys(items).length <= 8).optional(),
  cross_pool_restores: z.record(name, crossPoolRestore).refine((items) => Object.keys(items).length <= 8).optional(),
  thin_snapshot_retention: z.record(name, snapshotRetention).refine((items) => Object.keys(items).length <= 8).optional(),
  thin_snapshots: z.record(name, thinSnapshot).refine((items) => Object.keys(items).length <= 8).optional(),
  thin_volumes: z.record(name, thinVolume).refine((items) => Object.keys(items).length <= 8).optional(),
}).refine(({ state, plan }) => !plan || plan.kind === 'site-mount' &&
  (plan.action === 'create-volume-group' && state === 'absent' ||
    plan.action === 'retire-volume-group' && state === 'present'))

export const hostStorage = z.object({
  devices: z.record(name, disk.nullable()).refine((items) => Object.keys(items).length <= 8),
  volume_groups: z.record(name, volumeGroup).refine((items) => Object.keys(items).length <= 8 &&
    Object.entries(items).every(([alias, group]) =>
      (!group.plan || group.plan.target === alias) &&
      Object.entries(group.thin_pools ?? {}).every(([poolName, pool]) => {
        if (group.state === 'absent') return false
        if (!pool.plan) return true
        if (group.state === 'unavailable' || pool.plan.target !== alias) return false
        if (pool.state === 'absent') return readThinPoolCreateManifest(pool.plan.manifest)?.pool === poolName
        if (pool.plan.action === 'retire-thin-pool') {
          const intent = readThinPoolRetireManifest(pool.plan.manifest)
          return intent?.pool === poolName && intent.uuid === pool.uuid &&
            intent.data_bytes === pool.data_bytes && intent.metadata_bytes === pool.metadata_bytes
        }
        const intent = readThinPoolGrowthManifest(pool.plan.manifest)
        return intent?.pool === poolName && intent.data_before_bytes === pool.data_bytes &&
          intent.metadata_before_bytes === pool.metadata_bytes
      }) &&
      Object.entries(group.cross_pool_restores ?? {}).every(([target, restore]) => {
        if (group.state === 'absent' || restore.source_group === alias || !restore.source_group && restore.source === target) return false
        if (!restore.plan) return true
        const intent = readCrossPoolRestoreManifest(restore.plan.manifest)
        return group.state !== 'unavailable' && restore.plan.target === alias &&
          intent?.name === target && intent.source === restore.source && intent.source_group === restore.source_group &&
          intent.source_pool === restore.source_pool && intent.target_pool === restore.target_pool &&
          intent.size_bytes === restore.size_bytes
      }) &&
      Object.entries(group.thin_snapshot_retention ?? {}).every(([snapshotName, snapshot]) => {
        if (group.state === 'absent' || snapshotName === snapshot.pool) return false
        if (!snapshot.plan) return true
        const intent = readThinSnapshotRetireManifest(snapshot.plan.manifest)
        return group.state !== 'unavailable' && snapshot.plan.target === alias &&
          intent?.name === snapshotName && intent.pool === snapshot.pool && intent.uuid === snapshot.uuid &&
          intent.retain_until === snapshot.retain_until && intent.size_bytes === snapshot.size_bytes
      }) &&
      Object.entries(group.thin_snapshots ?? {}).every(([snapshotName, snapshot]) => {
        if (group.state === 'absent' || snapshotName === snapshot.origin || snapshotName === snapshot.pool) return false
        if (!snapshot.plan) return true
        const intent = readThinSnapshotManifest(snapshot.plan.manifest)
        return group.state !== 'unavailable' && snapshot.plan.target === alias &&
          intent?.name === snapshotName && intent.pool === snapshot.pool &&
          intent.origin === snapshot.origin && intent.size_bytes === snapshot.size_bytes && intent.restore === snapshot.restore
      }) &&
      Object.entries(group.thin_volumes ?? {}).every(([volumeName, volume]) => {
        if (group.state === 'absent' || volumeName === volume.pool) return false
        if (!volume.plan) return true
        const intent = readThinVolumeManifest(volume.plan.manifest)
        return (group.state === 'present' || group.state === 'in-use') && volume.plan.target === alias &&
          intent?.name === volumeName && intent.pool === volume.pool && intent.size_bytes === volume.size_bytes
      }))).optional(),
  mounts: z.record(name, mount).refine((items) => Object.keys(items).length <= 8),
})
