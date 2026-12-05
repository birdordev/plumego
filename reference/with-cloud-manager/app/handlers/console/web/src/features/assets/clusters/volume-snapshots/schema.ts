import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const content = z.object({
  name: z.string().min(1),
  driver: z.string().min(1),
  deletion_policy: z.enum(['Delete', 'Retain']),
})

const volumeSnapshot = z.object({
  uid: z.string().min(1),
  namespace: z.string().min(1),
  name: z.string().min(1),
  source_claim: z.string().min(1).optional(),
  snapshot_class: z.string().min(1).optional(),
  state: z.enum(['pending', 'ready', 'error', 'deleting', 'binding_unverified']),
  restore_size: z.string().max(64).optional(),
  content: content.optional(),
}).refine(({ state, content: binding }) => {
  if (state === 'ready') return binding !== undefined
  if (state === 'deleting' || state === 'binding_unverified') return binding === undefined
  return true
})

export type ClusterVolumeSnapshot = z.infer<typeof volumeSnapshot>
export const volumeSnapshotPageSchema = snapshotMetaSchema(512).extend({ snapshots: z.array(volumeSnapshot).max(100) })
  .transform(({ snapshots, ...meta }) => ({ ...meta, items: snapshots }))
