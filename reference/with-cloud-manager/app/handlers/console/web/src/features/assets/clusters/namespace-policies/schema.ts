import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const resource = z.string().min(1).max(317)
const quantity = z.string().min(1).max(64).optional()

const quota = z.object({
  scopes: z.array(z.string().min(1).max(63)).max(32).optional(),
  scope_selector: z.array(z.object({
    scope: z.string().min(1).max(63),
    operator: z.enum(['In', 'NotIn', 'Exists', 'DoesNotExist']),
    values: z.array(z.string().max(253)).max(32).optional(),
  })).max(32).optional(),
  resources: z.array(z.object({
    resource, configured: quantity, hard: quantity, used: quantity,
    state: z.enum(['limit_pending', 'usage_unreported', 'within_limit', 'at_limit', 'over_limit']),
  })).max(128),
})

const limitRange = z.object({
  type: z.enum(['Pod', 'Container', 'PersistentVolumeClaim']),
  resources: z.array(z.object({
    resource, min: quantity, max: quantity, default: quantity,
    default_request: quantity, max_limit_request_ratio: quantity,
  })).max(128),
})

const namespacePolicy = z.object({
  uid: z.string().min(1).max(128),
  namespace: z.string().min(1).max(63),
  name: z.string().min(1).max(253),
  kind: z.enum(['ResourceQuota', 'LimitRange']),
  quota: quota.optional(),
  limit_range: z.array(limitRange).max(32).optional(),
})

export const namespacePolicyPageSchema = snapshotMetaSchema(512).extend({
  policies: z.array(namespacePolicy).max(100),
}).transform(({ policies, ...page }) => ({ ...page, items: policies }))

export type ClusterNamespacePolicy = z.infer<typeof namespacePolicy>
