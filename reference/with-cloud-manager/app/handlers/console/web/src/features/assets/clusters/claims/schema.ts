import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const claimSchema = z.object({
  uid: z.string().min(1).max(128),
  namespace: z.string().min(1).max(63),
  name: z.string().min(1).max(253),
  phase: z.enum(['Pending', 'Bound', 'Lost', 'Unknown']),
  deleting: z.boolean(),
  storage_class: z.string().min(1).max(253).optional(),
  requested_storage: z.string().min(1).max(64).optional(),
  capacity: z.string().min(1).max(64).optional(),
  access_modes: z.array(z.enum(['ReadWriteOnce', 'ReadOnlyMany', 'ReadWriteMany', 'ReadWriteOncePod'])).max(4).optional(),
  volume_mode: z.enum(['Filesystem', 'Block']).optional(),
  volume: z.object({
    name: z.string().min(1).max(253),
    node_bound: z.boolean(),
    reclaim_policy: z.enum(['Delete', 'Retain', 'Recycle']).optional(),
  }).optional(),
})

export const claimPageSchema = snapshotMetaSchema(512).extend({
  claims: z.array(claimSchema).max(100),
}).transform(({ claims, ...page }) => ({ ...page, items: claims }))

export type ClusterClaim = z.infer<typeof claimSchema>
