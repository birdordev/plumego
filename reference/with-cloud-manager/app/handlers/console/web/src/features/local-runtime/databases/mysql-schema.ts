import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { localPlan } from '../delivery/api'

export const mysqlSchemaGrant = z.object({
  user: z.string(),
  host: z.string(),
  privileges: z.array(z.string().min(1)).max(18),
  grant_option: z.boolean(),
})

const mysqlGlobalGrant = z.object({
  privileges: z.array(z.string().min(1)).max(18),
  restricted: z.array(z.string().min(1)).max(18),
  grant_option: z.boolean(),
})

export const mysqlRoleAccess = z.object({
  direct_global: mysqlGlobalGrant.optional(),
  direct: mysqlSchemaGrant,
  roles: z.array(mysqlSchemaGrant.extend({
    global: mysqlGlobalGrant.optional(),
    direct_membership: z.boolean(), active_on_login: z.boolean(), mandatory: z.boolean().optional(), via_mandatory: z.boolean().optional(),
  })).max(50),
  activate_all_on_login: z.boolean(),
  mandatory_roles_configured: z.boolean(),
  mandatory_roles_analyzed: z.boolean().optional(),
})

export const mysqlObjectGrants = z.object({
  account: z.string(),
  database: z.string(),
  entries: z.array(z.object({
    kind: z.enum(['table', 'column', 'function', 'procedure']),
    object: z.string(),
    column: z.string().optional(),
    user: z.string(),
    host: z.string(),
    direct: z.boolean(),
    active_on_login: z.boolean(),
    via_mandatory: z.boolean(),
    privileges: z.array(z.string()).max(18),
    grant_option: z.boolean(),
  })).max(50),
})

export const mysqlDatabase = z.object({
  name: z.string().min(1),
  charset: z.string().min(1),
  collation: z.string().min(1),
})

const catalogGeneration = z.string().regex(/^[a-f0-9]{64}$/u).optional()
const instance = z.object({
  version: z.string(),
  read_only: z.boolean(),
  super_read_only: z.boolean(),
  database_count: z.number().int().nonnegative(),
  databases: z.array(mysqlDatabase).max(64),
})

export const mysqlInventory = z.discriminatedUnion('status', [
  z.object({ status: z.literal('observed'), checked_at: time, generation: catalogGeneration, instance,
    object_grant_catalog: z.boolean().optional(),
    role_accounts: z.array(z.string().min(1).max(256)).max(16).optional(),
    grant_databases: z.array(z.string().min(1)).max(16).optional(),
    acl_plans: z.array(localPlan.refine((plan) => plan.kind === 'site-mysql-database-acl')).max(8).optional(),
    create_plans: z.array(localPlan.refine((plan) => plan.kind === 'site-mysql-database')).max(8).optional(),
  }),
  z.object({ status: z.literal('unavailable'), checked_at: time, generation: catalogGeneration }),
])
