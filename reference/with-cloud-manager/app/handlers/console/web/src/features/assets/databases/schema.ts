import { z } from 'zod'
import { time } from '../../../shared/api/fields'

export const databaseSchema = z.object({
  product: z.string().min(1),
  engine: z.string().min(1),
  version: z.string().optional(),
})

const databaseBackupReplicaSchema = z.object({
  region: z.string().min(1).max(63),
  status: z.enum(['pending', 'syncing', 'ready', 'failed', 'unknown']),
})

export type DatabaseBackupReplica = z.infer<typeof databaseBackupReplicaSchema>

const backupSchema = z.object({
  id: z.string().min(1),
  kind: z.enum(['full', 'incremental', 'fragment', 'unknown']),
  mode: z.enum(['automatic', 'manual', 'unknown']),
  status: z.enum(['ready', 'pending', 'failed', 'deleting', 'unknown']),
  scope: z.enum(['instance', 'database_set']).optional(),
  format: z.enum(['package', 'per_database']).optional(),
  started_at: time,
  ended_at: time.optional(),
  size_bytes: z.string().regex(/^\d+$/).optional(),
  recovery_eligible: z.boolean().optional(),
  file_recovery_eligible: z.boolean().optional(),
  replicas: z.array(databaseBackupReplicaSchema).max(16).optional(),
})

export const databaseBackupPageSchema = z.object({
  observed_at: time,
  window_start: time,
  window_end: time,
  backups: z.array(backupSchema).max(100),
  total: z.number().int().nonnegative(),
  next_offset: z.number().int().positive().optional(),
})

export type DatabaseBackupPage = z.infer<typeof databaseBackupPageSchema>

export const databaseRestoreWindowsSchema = z.object({
  observed_at: time,
  scope: z.enum(['instance', 'source_instance']),
  windows: z.array(z.object({ start_at: time, end_at: time })).max(512),
})
