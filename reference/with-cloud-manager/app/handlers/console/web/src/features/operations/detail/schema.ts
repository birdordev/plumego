import { z } from 'zod'
import { operationSchema } from '../schema'
import { deploymentViewSchema } from './bare-metal-deployment/schema'
import { computeIntents } from './intents/compute'
import { renameIntents } from './intents/asset-rename'
import { databaseRecoveryIntent } from './intents/database-recovery'
import { dnsIntents } from './intents/dns'
import { loadBalancerIntents } from './intents/load-balancer'
import { networkIntents } from './intents/network'

export const operationDetailSchema = operationSchema.extend({
  account: z.string(),
  region: z.string(),
  provider_request_id: z.string().optional(),
  can_retry_power_observation: z.boolean().optional(),
  can_retry_deletion_observation: z.boolean().optional(),
  requires_deletion_disk_observation: z.boolean().optional(),
  can_retry_volume_observation: z.boolean().optional(),
  can_cancel_before_dispatch: z.boolean().optional(),
  catalog_template: z.string().optional(),
  catalog_version: z.number().int().optional(),
  ticket_policy_revision: z.string().regex(/^[1-9][0-9]*$/).optional(),
  bucket_encryption_intent: z.object({
    location: z.string(),
    current_state: z.literal('unconfigured'),
    target_state: z.literal('aes256'),
  }).optional(),
  bucket_public_access_block_intent: z.object({
    location: z.string().min(1), current_state: z.enum(['disabled', 'partial']), target_state: z.literal('enabled'),
  }).optional(),
  bucket_versioning_intent: z.object({
    location: z.string(),
    current_state: z.enum(['disabled', 'enabled', 'suspended']),
    target_state: z.enum(['enabled', 'suspended']),
  }).optional(),
  bare_metal_deployment: deploymentViewSchema.optional(),
  database_recovery_intent: databaseRecoveryIntent.optional(),
  database_backup_intent: z.object({
    engine: z.enum(['mysql', 'postgresql', 'sqlserver', 'mariadb']),
    name: z.string().min(1).max(64).optional(),
    backup_id: z.string().optional(),
    provider_job_id: z.string().regex(/^[1-9][0-9]{0,19}$/).optional(),
    provider_backup_id: z.string().optional(),
    backup_method: z.enum(['Physical', 'Snapshot', 'Logical', 'Instance']).optional(),
  }).optional(),
  cache_recovery_intent: z.object({
    source_id: z.string(), backup_id: z.string(), backup_operation_id: z.string().optional(), name: z.string(), vpc_id: z.string(),
    subnet_id: z.string(), security_group_id: z.string(), zone: z.string(), target_id: z.string().optional(),
    destination_id: z.string().optional(), destination_revision: z.int().positive().optional(),
    destination_mode: z.enum(['cluster', 'proxy']).optional(), proxy_multi_db: z.boolean().optional(),
  }).optional(),
  cache_backup_intent: z.object({
    backup_id: z.string().optional(),
    backup_file_ids: z.array(z.string()).max(5000).optional(),
    provider_job_ids: z.array(z.string()).max(256).optional(),
    ownership_revision: z.int().positive(),
  }).optional(),
  ...computeIntents,
  ...renameIntents,
  ...dnsIntents,
  ...loadBalancerIntents,
  ...networkIntents,
})

export type OperationDetail = z.infer<typeof operationDetailSchema>
