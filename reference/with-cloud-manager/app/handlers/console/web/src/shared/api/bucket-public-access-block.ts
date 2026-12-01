import { z } from 'zod'

export const bucketPublicAccessBlockState = z.enum(['enabled', 'partial', 'disabled'])

export function supportsBucketPublicAccessBlock(provider: string) {
  return provider === 'alibaba-ecs' || provider === 'huawei-ecs'
}
