import { z } from 'zod'

const alignedSize = z.number().int().min(1024).max(Number.MAX_SAFE_INTEGER).multipleOf(512)
const growth = z.strictObject({ before_bytes: alignedSize, target_bytes: alignedSize })
  .refine(({ before_bytes, target_bytes }) => before_bytes < target_bytes)

export function isLVMGrowth(action: string) {
  return action === 'grow-logical-volume' || action === 'grow-physical-volume'
}

export function isPartitionGrowth(action: string) {
  return action === 'grow-partition' || action === 'grow-partition-online' || action === 'refresh-partition-capacity'
}

export function readMountGrowth(raw?: string, partition = false) {
  if (!raw) return undefined
  try {
    const result = growth.safeParse(JSON.parse(raw))
    if (!result.success || JSON.stringify(result.data) !== raw) return undefined
    const { before_bytes, target_bytes } = result.data
    return partition || before_bytes % 1024 === 0 && target_bytes % 1024 === 0 ? result.data : undefined
  } catch {
    return undefined
  }
}

const membership = z.strictObject({ device_bytes: alignedSize })

export function isLVMMembership(action: string) {
  return action === 'initialize-physical-volume' || action === 'attach-physical-volume' || action === 'detach-physical-volume'
}

export function readLVMMembership(raw?: string) {
  if (!raw) return undefined
  try {
    const parsed = membership.safeParse(JSON.parse(raw))
    return parsed.success && JSON.stringify(parsed.data) === raw ? parsed.data : undefined
  } catch {
    return undefined
  }
}
