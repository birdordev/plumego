import { z } from 'zod'
import { recoveryDatabaseNames } from '../../../../shared/api/database-recovery'
import { time } from '../../../../shared/api/fields'

export const databaseRecoveryIntent = z.object({
  source_id: z.string(), name: z.string(), restore_time: time.optional(), backup_id: z.string().optional(), observed_at: time,
  engine: z.enum(['mysql', 'postgresql', 'sqlserver']).optional(),
  vpc_id: z.string(), subnet_id: z.string(), security_group_id: z.string(), zone: z.string(),
  flavor: z.string(), storage_type: z.string(), storage_gib: z.number().int(), target_id: z.string().optional(),
  destination_id: z.string().optional(), destination_revision: z.number().int().positive().optional(),
  destination_region: z.string().optional(),
  database_names: recoveryDatabaseNames.optional(),
  backup_file_id: z.string().optional(),
  cpu: z.number().int().positive().optional(), memory_mib: z.number().int().positive().optional(),
  can_retry_observation: z.boolean().optional(),
})
