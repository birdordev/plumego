import { z } from 'zod'
import { snapshotMetaSchema } from '../snapshot'

const count = z.number().int().min(0).max(1_000_000)
const workloadSchema = z.object({
  uid: z.string().min(1).max(128),
  namespace: z.string().min(1).max(63),
  kind: z.enum(['Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob']),
  name: z.string().min(1).max(253),
  generation: z.string().regex(/^[1-9][0-9]{0,18}$/).optional(),
  rollout_state: z.enum(['deadline_exceeded', 'complete', 'scaled_to_zero']).optional(),
  job: z.object({
    state: z.enum(['complete', 'failed']).optional(),
    finished_at: z.string().optional(),
    scheduled_at: z.string().optional(),
    failure_code: z.enum(['backoff_limit_exceeded', 'deadline_exceeded', 'pod_failure_policy', 'failed']).optional(),
    cron_job: z.object({ uid: z.string().min(1).max(128), name: z.string().min(1).max(253) }).optional(),
  }).optional(),
  cron_job: z.object({
    schedule: z.string().min(1).max(256),
    time_zone: z.string().max(128).optional(),
    concurrency_policy: z.enum(['Allow', 'Forbid', 'Replace']).optional(),
    starting_deadline_seconds: z.string().regex(/^(0|[1-9][0-9]{0,18})$/).optional(),
    last_scheduled_at: z.string().optional(),
    last_successful_at: z.string().optional(),
    latest_run: z.object({
      state: z.enum(['unobserved', 'observed', 'complete', 'failed', 'ambiguous']),
      job_uid: z.string().min(1).max(128).optional(),
    }).optional(),
  }).optional(),
  desired: count.optional(),
  ready: count.optional(),
  active: count.optional(),
  succeeded: count.optional(),
  failed: count.optional(),
  suspended: z.boolean().optional(),
})

export const workloadPageSchema = snapshotMetaSchema(5000).extend({
  workloads: z.array(workloadSchema).max(100),
}).transform(({ workloads, ...page }) => ({ ...page, items: workloads }))

export type Workload = z.infer<typeof workloadSchema>
