import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const quantity = z.string().min(1).max(64).optional()
const resources = z.object({ cpu: quantity, memory: quantity, pods: quantity, ephemeral_storage: quantity }).optional()
const condition = z.enum(['True', 'False', 'Unknown'])
const conditions = z.object({
  memory_pressure: condition.optional(),
  disk_pressure: condition.optional(),
  pid_pressure: condition.optional(),
  network_unavailable: condition.optional(),
})
const nodeSchema = z.object({
  uid: z.string().min(1).max(128),
  name: z.string().min(1).max(253),
  ready: condition,
  conditions: conditions.optional(),
  unschedulable: z.boolean(),
  kubelet_version: z.string().max(128).optional(),
  capacity: resources,
  allocatable: resources,
})

export const nodePageSchema = snapshotMetaSchema(2000).extend({
  nodes: z.array(nodeSchema).max(100),
}).transform(({ nodes, ...page }) => ({ ...page, items: nodes }))

export type ClusterNode = z.infer<typeof nodeSchema>
