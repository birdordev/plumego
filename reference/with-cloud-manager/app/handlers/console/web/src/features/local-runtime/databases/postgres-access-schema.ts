import { z } from 'zod'

const oid = z.number().int().min(1).max(4_294_967_295)
const identifier = z.string().min(1).max(256)

export const postgresRole = z.strictObject({
  oid,
  name: identifier,
  login: z.boolean(),
  superuser: z.boolean(),
  create_database: z.boolean(),
  create_role: z.boolean(),
  replication: z.boolean(),
  bypass_rls: z.boolean(),
  connection_limit: z.number().int().min(-1).max(2_147_483_647),
})

export const postgresGrant = z.strictObject({
  grantee_oid: z.number().int().min(0).max(4_294_967_295),
  grantee: z.string().max(256),
  grantor_oid: oid,
  grantor: identifier,
  privilege: z.enum(['CONNECT', 'CREATE', 'TEMPORARY']),
  grant_option: z.boolean(),
})
