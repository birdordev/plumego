import { z } from 'zod'
import { bucketReplicationState } from '@/shared/api/bucket-data-protection'
import { bucketPublicAccessBlockState } from '@/shared/api/bucket-public-access-block'
import { bucketACLState } from '@/shared/api/bucket-acl'
import { time } from '@/shared/api/fields'

export const objectBucketSchema = z.object({
  product: z.string().min(1),
  location: z.string().min(1),
  storage_class: z.string().optional(),
  created_at: time,
})

export const bucketVersioningSchema = z.object({
  state: z.enum(['disabled', 'enabled', 'suspended']),
  observed_at: time,
})

export const bucketEncryptionSchema = z.object({
  state: z.enum(['unconfigured', 'aes256', 'sm4', 'kms']),
  observed_at: time,
})

export const bucketReplicationSchema = z.object({
  state: bucketReplicationState,
  observed_at: time,
})

export const bucketACLSchema = z.object({ state: bucketACLState, observed_at: time })

export const bucketPublicAccessBlockSchema = z.object({ state: bucketPublicAccessBlockState, observed_at: time })
