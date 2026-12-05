import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const selector = z.enum(['all', 'filtered'])
const portNumber = z.number().int().min(1).max(65535)
const port = z.object({
  protocol: z.enum(['TCP', 'UDP', 'SCTP']),
  name: z.string().min(1).max(15).optional(),
  number: portNumber.optional(), end: portNumber.optional(),
}).refine(({ name, number, end }) => end === undefined ? !name || number === undefined : !name && number !== undefined && end >= number)
const peer = z.union([
  z.strictObject({ namespace_selector: z.enum(['local', 'all', 'filtered']), pod_selector: selector }),
  z.strictObject({ address_family: z.enum(['IPv4', 'IPv6']), excluded_cidrs: z.number().int().min(1).max(128).optional() }),
])
const direction = z.object({ rules: z.array(z.object({ ports: z.array(port).max(128), peers: z.array(peer).max(128) })).max(128) })
const policy = z.object({
  uid: z.string().min(1), namespace: z.string().min(1), name: z.string().min(1), pod_selector: selector,
  ingress: direction.optional(), egress: direction.optional(),
}).refine(({ ingress, egress }) => ingress !== undefined || egress !== undefined)

export type ClusterNetworkPolicy = z.infer<typeof policy>
export type NetworkDirection = z.infer<typeof direction>
export type NetworkPeer = z.infer<typeof peer>
export type NetworkPort = z.infer<typeof port>
export const networkPolicyPageSchema = snapshotMetaSchema(512).extend({ policies: z.array(policy).max(100) })
  .transform(({ policies, ...meta }) => ({ ...meta, items: policies }))
