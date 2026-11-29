import { z } from 'zod'
import { time } from '../../../../shared/api/fields'
import { request } from '../../../session/client'
import { clusterSnapshotReader } from '../snapshot'
import { workloadPageSchema } from './schema'

export const readWorkloads = clusterSnapshotReader('workloads', workloadPageSchema)

const workloadStatus = z.object({
  state: z.enum(['not_configured', 'paused', 'pending', 'observing', 'retrying', 'stale']),
  snapshot: z.object({ watch_round_started_at: time.optional() }).optional(),
})

export function readWorkloadStatus(target: string, signal: AbortSignal) {
  return request(target, { signal }, workloadStatus)
}
