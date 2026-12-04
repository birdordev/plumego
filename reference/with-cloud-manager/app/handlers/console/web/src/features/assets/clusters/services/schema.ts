import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const count = z.number().int().nonnegative()
const port = z.number().int().min(1).max(65535)

export const serviceEndpointsSchema = z.object({
  slices: count.max(1024),
  unverified_slices: count.max(1024),
  addresses: count.max(32768),
  ready: count.max(32768),
  terminating: count.max(32768),
})

const service = z.object({
  uid: z.string().min(1).max(128),
  namespace: z.string().min(1).max(63),
  name: z.string().min(1).max(253),
  type: z.enum(['ClusterIP', 'NodePort', 'LoadBalancer', 'ExternalName']),
  headless: z.boolean(),
  external_ip_count: count.max(128),
  load_balancer_ingress_count: count.max(128),
  publish_not_ready_addresses: z.boolean(),
  ports: z.array(z.object({
    name: z.string().min(1).max(63).optional(),
    protocol: z.enum(['TCP', 'UDP', 'SCTP']),
    port,
    node_port: port.optional(),
  })).max(128).optional(),
  endpoints: serviceEndpointsSchema.optional(),
})

export const servicePageSchema = snapshotMetaSchema(512).extend({
  services: z.array(service).max(100),
}).transform(({ services, ...page }) => ({ ...page, items: services }))

export type ClusterService = z.infer<typeof service>
