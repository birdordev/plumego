import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { localPlan } from '../delivery/api'

export const postgresDatabase = z.strictObject({
  oid: z.number().int().min(1).max(4_294_967_295),
  name: z.string().min(1).max(256),
  owner: z.string().min(1).max(256),
  accepts_connections: z.boolean(),
  connection_limit: z.number().int().min(-2).max(2_147_483_647),
  connections: z.number().int().min(0).max(2_147_483_647),
})

const instance = z.strictObject({
  version_number: z.number().int().min(100_000).max(999_999),
  standby: z.boolean(),
  database_count: z.number().int().min(0).max(4_294_967_295),
  databases: z.array(postgresDatabase).max(64),
}).refine((value) => value.databases.length === Math.min(value.database_count, 64))

export const postgresInventory = z.discriminatedUnion('status', [
  z.strictObject({ status: z.literal('observed'), checked_at: time, access_catalog: z.boolean().optional(), access_details: z.boolean().optional(), generation: z.string().regex(/^[a-f0-9]{64}$/u).optional(),
    role_plans: z.array(localPlan.refine((plan) => plan.kind === 'site-postgres-role')).max(8).optional(),
    membership_plans: z.array(localPlan.refine((plan) => plan.kind === 'site-postgres-membership')).max(8).optional(),
    database_acl_plans: z.array(localPlan.refine((plan) => plan.kind === 'site-postgres-database-acl')).max(8).optional(), instance }),
  z.strictObject({ status: z.literal('unavailable'), checked_at: time, access_catalog: z.boolean().optional(), access_details: z.boolean().optional(), generation: z.string().regex(/^[a-f0-9]{64}$/u).optional() }),
])
