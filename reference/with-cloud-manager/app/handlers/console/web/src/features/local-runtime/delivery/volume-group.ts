import { z } from 'zod'

const manifest = z.strictObject({
  device_count: z.number().int().min(1).max(8),
  device_bytes: z.number().int().positive().max(Number.MAX_SAFE_INTEGER).multipleOf(512),
  extent_bytes: z.number().int().min(128 * 1024).max(2 ** 30).refine((value) => (value & (value - 1)) === 0),
})

export function isVolumeGroupAction(action: string) {
  return action === 'create-volume-group' || action === 'retire-volume-group'
}

export function readVolumeGroupManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

const lvmName = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const thinVolumeManifest = z.strictObject({
  name: lvmName,
  pool: lvmName,
  size_bytes: z.number().int().positive().max(Number.MAX_SAFE_INTEGER).multipleOf(128 * 1024),
}).refine(({ name, pool }) => name !== pool)

export function readThinVolumeManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = thinVolumeManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

const poolBytes = z.number().int().positive().max(Number.MAX_SAFE_INTEGER).multipleOf(128 * 1024)
const metadataBytes = poolBytes.min(2 ** 21).max(15 * 2 ** 30)
const thinPoolGrowthManifest = z.strictObject({
  pool: lvmName,
  data_before_bytes: poolBytes,
  data_target_bytes: poolBytes,
  metadata_before_bytes: metadataBytes,
  metadata_target_bytes: metadataBytes,
}).refine((value) => value.data_target_bytes >= value.data_before_bytes &&
  value.metadata_target_bytes >= value.metadata_before_bytes &&
  (value.data_target_bytes > value.data_before_bytes || value.metadata_target_bytes > value.metadata_before_bytes))

export function readThinPoolGrowthManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = thinPoolGrowthManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

const thinPoolCreateManifest = z.strictObject({
  pool: lvmName,
  data_bytes: poolBytes,
  metadata_bytes: metadataBytes,
  chunk_bytes: z.number().int().min(64 * 1024).max(2 ** 30).multipleOf(64 * 1024),
}).refine(({ data_bytes, chunk_bytes }) => data_bytes % chunk_bytes === 0 && data_bytes / chunk_bytes < 2 ** 28)

export function readThinPoolCreateManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = thinPoolCreateManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

export const lvmUUID = z.string().regex(/^[A-Za-z0-9]{6}(-[A-Za-z0-9]{4}){5}-[A-Za-z0-9]{6}$/u)
const thinPoolRetireManifest = z.strictObject({
  pool: lvmName,
  uuid: lvmUUID,
  data_uuid: lvmUUID,
  metadata_uuid: lvmUUID,
  data_bytes: poolBytes,
  metadata_bytes: metadataBytes,
}).refine(({ uuid, data_uuid, metadata_uuid }) =>
  uuid !== data_uuid && uuid !== metadata_uuid && data_uuid !== metadata_uuid)

export function readThinPoolRetireManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = thinPoolRetireManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

const thinSnapshotManifest = z.strictObject({
  name: lvmName,
  pool: lvmName,
  pool_uuid: lvmUUID,
  origin: lvmName,
  origin_uuid: lvmUUID,
  size_bytes: poolBytes,
  restore: z.literal(true).optional(),
}).refine(({ name, pool, origin, pool_uuid, origin_uuid }) =>
  name !== pool && name !== origin && pool !== origin && pool_uuid !== origin_uuid)

export function readThinSnapshotManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = thinSnapshotManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

export const snapshotRetentionDeadline = z.iso.datetime({ precision: 0 })
const thinSnapshotRetireManifest = z.strictObject({
  name: lvmName,
  uuid: lvmUUID,
  pool: lvmName,
  pool_uuid: lvmUUID,
  retain_until: snapshotRetentionDeadline,
  size_bytes: poolBytes,
}).refine(({ name, pool, uuid, pool_uuid }) => name !== pool && uuid !== pool_uuid)

export function readThinSnapshotRetireManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = thinSnapshotRetireManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}

const crossPoolRestoreManifest = z.strictObject({
  name: lvmName,
  source: lvmName,
  source_uuid: lvmUUID,
  source_pool: lvmName,
  source_pool_uuid: lvmUUID,
  target_pool: lvmName,
  target_pool_uuid: lvmUUID,
  size_bytes: poolBytes,
  source_group: lvmName.optional(),
  source_group_uuid: lvmUUID.optional(),
}).refine(({ name, source, source_pool, target_pool, source_uuid, source_pool_uuid, target_pool_uuid, source_group, source_group_uuid }) =>
  name !== target_pool && source !== source_pool && (source_group
    ? !!source_group_uuid && new Set([source_uuid, source_pool_uuid, target_pool_uuid, source_group_uuid]).size === 4
    : !source_group_uuid && new Set([name, source, source_pool, target_pool]).size === 4 &&
      new Set([source_uuid, source_pool_uuid, target_pool_uuid]).size === 3))

export function readCrossPoolRestoreManifest(raw?: string) {
  if (!raw) return undefined
  try {
    const result = crossPoolRestoreManifest.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}
