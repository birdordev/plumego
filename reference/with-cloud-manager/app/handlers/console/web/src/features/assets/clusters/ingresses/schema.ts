import { z } from 'zod'
import { serviceEndpointsSchema } from '../services/schema'
import { snapshotMetaSchema } from '../snapshot'

const name = z.string().min(1).max(253)
const classObservation = z.discriminatedUnion('state', [
  z.object({ state: z.literal('missing') }),
  z.object({
    state: z.literal('resolved'),
    uid: z.string().min(1).max(128),
    controller: z.string().min(1).max(250),
    default: z.boolean(),
    parameters_scope: z.enum(['Cluster', 'Namespace']).optional(),
  }),
])
const backend = z.object({
  name,
  port_name: z.string().min(1).max(63).optional(),
  port: z.number().int().min(1).max(65535).optional(),
  service_uid: z.string().min(1).max(128).optional(),
  state: z.enum(['service_missing', 'service_port_missing', 'external_name',
    'endpoints_unverified', 'no_ready_addresses', 'reported_ready']),
  publish_not_ready_addresses: z.boolean().optional(),
  endpoints: serviceEndpointsSchema.optional(),
})

const route = z.object({
  host: name.optional(),
  path: z.string().max(1024).optional(),
  path_type: z.enum(['Exact', 'Prefix', 'ImplementationSpecific']).optional(),
  default_backend: z.boolean(),
  service: backend.optional(),
  resource: z.object({ name, kind: z.string().min(1).max(63), api_group: name.optional() }).optional(),
})

const ingress = z.object({
  uid: z.string().min(1).max(128),
  namespace: z.string().min(1).max(63),
  name,
  class_name: name.optional(),
  class_observation: classObservation.optional(),
  tls_configured: z.boolean(),
  tls_hosts: z.array(name).max(128).optional(),
  load_balancer_ingress_count: z.number().int().min(0).max(128),
  routes: z.array(route).max(128),
})

export const ingressPageSchema = snapshotMetaSchema(512).extend({
  ingresses: z.array(ingress).max(100),
}).transform(({ ingresses, ...page }) => ({ ...page, items: ingresses }))

export type ClusterIngress = z.infer<typeof ingress>
export type IngressRoute = z.infer<typeof route>
