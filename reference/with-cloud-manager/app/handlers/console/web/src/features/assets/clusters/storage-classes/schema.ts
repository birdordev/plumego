import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const storageClass = z.object({
  uid: z.string().min(1),
  name: z.string().min(1),
  provisioner: z.string().min(1),
  reclaim_policy: z.enum(['Delete', 'Retain', 'unspecified']),
  volume_binding_mode: z.enum(['Immediate', 'WaitForFirstConsumer']),
  default: z.boolean(),
  allow_expansion: z.boolean(),
  topology_limited: z.boolean(),
})

export type ClusterStorageClass = z.infer<typeof storageClass>
export const storageClassPageSchema = snapshotMetaSchema(512).extend({ classes: z.array(storageClass).max(100) })
  .transform(({ classes, ...meta }) => ({ ...meta, items: classes }))
