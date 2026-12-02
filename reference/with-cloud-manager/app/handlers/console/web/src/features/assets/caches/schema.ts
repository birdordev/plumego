import { z } from 'zod'
import { time } from '../../../shared/api/fields'

export const cacheSchema = z.object({
  product: z.string().min(1),
  engine: z.enum(['redis', 'memcached', 'ckv']),
  version: z.string().optional(),
  capacity_mib: z.number().positive().optional(),
})

const cacheBackup = z.object({
  id: z.string().min(1), scope: z.enum(['instance', 'node', 'cluster']),
  mode: z.enum(['automatic', 'manual', 'configuration', 'unknown']),
  status: z.enum(['ready', 'pending', 'failed', 'expired', 'deleted', 'locked', 'exporting', 'unknown']),
  started_at: time, ended_at: time.optional(), expires_at: time.optional(), restorable: z.boolean().optional(),
  size_bytes: z.string().regex(/^\d+$/).optional(),
})
export const cacheBackupPageSchema = z.object({
  observed_at: time, window_start: time, window_end: time, backups: z.array(cacheBackup).max(100),
  total: z.int().min(0).max(5000), next_offset: z.int().min(1).max(4999).optional(),
})
export type CacheBackupPage = z.infer<typeof cacheBackupPageSchema>

export const cacheRecoverySourcesSchema = z.object({
  items: z.array(z.object({
    backup_operation_id: z.string().regex(/^[A-Z2-7]{26}$/), completed_at: time, not_after: time, file_count: z.int().min(2).max(256),
  })).max(100),
  next: z.string().min(1).max(1024).optional(),
})
