import { z } from 'zod'
import { bucketLifecycleState } from '@/shared/api/bucket-data-protection'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'

const ruleCount = z.number().int().min(0).max(1000)
const bucketLifecycleSummary = z.object({
  status: bucketLifecycleState,
  enabled_rules: ruleCount,
  disabled_rules: ruleCount,
  current_expiration_rules: ruleCount,
  previous_expiration_rules: ruleCount,
  delete_marker_rules: ruleCount,
  transition_rules: ruleCount,
  multipart_cleanup_rules: ruleCount,
})

const schema = z.object({ summary: bucketLifecycleSummary, observed_at: time })
export type BucketLifecycleSummary = z.infer<typeof bucketLifecycleSummary>

export function readBucketLifecycle(target: string, signal: AbortSignal) {
  return request(target, { signal }, schema)
}
