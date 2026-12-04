import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const count = z.int32().nonnegative()
const autoscaler = z.object({
  target_api_version: z.string().max(317).optional(),
  target_kind: z.string().min(1).max(128),
  target_name: z.string().min(1).max(253),
  min_replicas: count,
  max_replicas: count.positive(),
  current_replicas: count.optional(),
  desired_replicas: count.optional(),
})
const budget = z.object({
  selector: z.enum(['none', 'all', 'filtered']),
  min_available: z.string().regex(/^\d{1,10}%?$/).optional(),
  max_unavailable: z.string().regex(/^\d{1,10}%?$/).optional(),
  unhealthy_eviction_policy: z.enum(['IfHealthyBudget', 'AlwaysAllow']),
  status: z.object({
    allowed: count, current_healthy: count, desired_healthy: count, expected_pods: count,
  }).optional(),
})

const object = z.object({
  uid: z.string().min(1).max(128),
  namespace: z.string().min(1).max(63),
  name: z.string().min(1).max(253),
  observed: z.boolean(),
})

const policy = z.discriminatedUnion('kind', [
  object.extend({ kind: z.literal('HorizontalPodAutoscaler'), autoscaler }),
  object.extend({ kind: z.literal('PodDisruptionBudget'), disruption_budget: budget }),
]).refine((value) => {
  if (value.kind === 'PodDisruptionBudget') return value.observed === (value.disruption_budget.status !== undefined)
  return !value.observed || (value.autoscaler.current_replicas !== undefined && value.autoscaler.desired_replicas !== undefined)
})

export const workloadPolicyPageSchema = snapshotMetaSchema(512).extend({
  policies: z.array(policy).max(100),
}).transform(({ policies, ...page }) => ({ ...page, items: policies }))

export type ClusterWorkloadPolicy = z.infer<typeof policy>
export type Autoscaler = z.infer<typeof autoscaler>
export type DisruptionBudget = z.infer<typeof budget>
