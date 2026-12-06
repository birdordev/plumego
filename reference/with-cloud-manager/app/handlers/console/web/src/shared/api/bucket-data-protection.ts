import { z } from 'zod'

export const bucketReplicationState = z.enum(['unconfigured', 'inactive', 'active', 'transitioning'])
export const bucketLifecycleState = z.enum(['unconfigured', 'inactive', 'active'])
export const bucketRetentionState = z.enum(['unconfigured', 'object_lock', 'bucket_in_progress', 'bucket_locked'])
