import { z } from 'zod'
import { bucketPublicAccessBlockState } from '@/shared/api/bucket-public-access-block'
import { bucketACLState } from '@/shared/api/bucket-acl'
import { bucketLifecycleState, bucketReplicationState, bucketRetentionState } from '@/shared/api/bucket-data-protection'
import { account, time } from '@/shared/api/fields'
import { pageSchema } from '@/shared/api/page'
import { request } from '@/features/session/client'

const unobserved = z.object({ status: z.literal('unobserved') })
function observed<S extends z.ZodType<string>>(state: S) {
  return z.object({ status: z.enum(['fresh', 'stale']), state, observed_at: time })
}

function observation<S extends z.ZodType<string>>(state: S) {
  return z.discriminatedUnion('status', [unobserved, observed(state)])
}

const count = z.int().nonnegative()
const observations = z.object({ fresh: count, stale: count, unobserved: count, flagged: count })
const blockCounts = observations.extend({ not_applicable: count })
const summary = z.object({
  total: count, inventory_unavailable: count, encryption: observations, versioning: observations,
  acl: observations.optional(), public_access_block: blockCounts.optional(),
  replication: observations.optional(), lifecycle: observations.optional(), retention: observations.optional(),
})
  .refine(({ total, inventory_unavailable, encryption, versioning, acl, replication, lifecycle, retention, public_access_block: block }) => inventory_unavailable <= total &&
    (!block || (block.fresh + block.stale + block.unobserved + block.not_applicable === total && block.flagged <= block.fresh)) &&
    [encryption, versioning, acl, replication, lifecycle, retention].every((item) => !item || (
      item.fresh + item.stale + item.unobserved === total && item.flagged <= item.fresh && item.unobserved >= inventory_unavailable
    )))

const bucket = z.object({
  id: z.string().min(1), name: z.string().min(1), account, location: z.string().min(1),
  provider: z.enum(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs']), inventory_available: z.boolean(),
  encryption: observation(z.enum(['unconfigured', 'aes256', 'sm4', 'kms'])),
  versioning: observation(z.enum(['disabled', 'enabled', 'suspended'])),
  acl: observation(bucketACLState).optional(),
  public_access_block: z.union([observation(bucketPublicAccessBlockState), z.object({ status: z.literal('not_applicable') })]).optional(),
  replication: observation(bucketReplicationState).optional(),
  lifecycle: z.discriminatedUnion('status', [unobserved, observed(bucketLifecycleState).extend({ expiration_configured: z.boolean() })]).optional(),
  retention: observation(bucketRetentionState).optional(),
})

const report = pageSchema(bucket).extend({
  as_of: time, window_seconds: z.int().min(60).max(604800), summary,
})

export type BucketProtectionReport = z.infer<typeof report>

export function readBucketProtection(path: string, signal: AbortSignal) {
  return request(path, { signal }, report)
}
