import { z } from 'zod'

const alignedSize = z.number().int().min(1024).max(Number.MAX_SAFE_INTEGER).multipleOf(1024)
const growth = z.strictObject({ before_bytes: alignedSize, target_bytes: alignedSize })
  .refine(({ before_bytes, target_bytes }) => before_bytes < target_bytes)

export function readMountGrowth(raw?: string) {
  if (!raw) return undefined
  try {
    const result = growth.safeParse(JSON.parse(raw))
    return result.success && JSON.stringify(result.data) === raw ? result.data : undefined
  } catch {
    return undefined
  }
}
