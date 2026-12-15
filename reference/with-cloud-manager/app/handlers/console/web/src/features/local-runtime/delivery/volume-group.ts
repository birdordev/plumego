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
