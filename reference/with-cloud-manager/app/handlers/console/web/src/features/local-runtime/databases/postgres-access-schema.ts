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

export const postgresMembership = z.strictObject({
  role_oid: oid,
  role: identifier,
  member_oid: oid,
  member: identifier,
  grantor_oid: oid,
  grantor: identifier,
  admin_option: z.boolean(),
  inherit_option: z.boolean().optional(),
  set_option: z.boolean().optional(),
})

const privilege = z.strictObject({ allowed: z.boolean(), grant_option: z.boolean() })

export const postgresEffective = z.strictObject({
  role_oid: oid,
  role: identifier,
  login: z.boolean(),
  connect: privilege,
  create: privilege,
  temporary: privilege,
})
