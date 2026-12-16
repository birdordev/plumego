import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { translate } from '@/shared/i18n/runtime'
import { readDatabaseCatalog } from './database-catalog-read'
import { mysqlDatabase, mysqlObjectGrants, mysqlRoleAccess, mysqlSchemaGrant } from './mysql-schema'

const page = z.strictObject({
  databases: z.null(),
  mysql_databases: z.array(mysqlDatabase).max(50),
  more: z.boolean(),
}).refine((result) => !result.more || result.mysql_databases.length === 50)

const grants = z.strictObject({
  databases: z.null(),
  mysql_grants: z.array(mysqlSchemaGrant).max(50),
  more: z.boolean(),
}).refine((result) => !result.more || result.mysql_grants.length === 50)

const roleAccess = z.strictObject({
  databases: z.null(),
  mysql_role_access: mysqlRoleAccess,
  more: z.boolean(),
}).refine((result) => !result.more || result.mysql_role_access.roles.length === 50)

const objectGrants = z.strictObject({
  databases: z.null(),
  mysql_object_grants: mysqlObjectGrants,
  more: z.boolean(),
}).refine((result) => !result.more || result.mysql_object_grants.entries.length === 50)

const state = z.discriminatedUnion('status', [
  z.strictObject({ id: z.string(), expires_at: time, status: z.enum(['pending', 'claimed', 'unavailable']) }),
  z.strictObject({ id: z.string(), expires_at: time, status: z.literal('ready'), page: z.union([page, grants, roleAccess, objectGrants]) }),
])

export type MySQLCatalogPage = z.infer<typeof page> & { id: string }

export async function loadMySQLCatalog(connector: string, instance: string, filter: string, previous: string | undefined,
  signal: AbortSignal): Promise<MySQLCatalogPage> {
  const result = await readDatabaseCatalog(connector + '/mysql-catalog/reads', { instance, filter, previous }, state, signal)
  if (result.status !== 'ready' || !('mysql_databases' in result.page)) throw new Error(translate('mysql_inventory.catalog_unavailable'))
  return { ...result.page, id: result.id }
}

export type MySQLGrantPage = z.infer<typeof grants> & { id: string }

export async function loadMySQLGrantCatalog(connector: string, instance: string, database: string, filter: string,
  previous: string | undefined, signal: AbortSignal): Promise<MySQLGrantPage> {
  const result = await readDatabaseCatalog(connector + '/mysql-catalog/reads',
    { instance, view: 'mysql-grants', database_name: database, filter, previous }, state, signal)
  if (result.status !== 'ready' || !('mysql_grants' in result.page)) throw new Error(translate('mysql_inventory.grants_unavailable'))
  return { ...result.page, id: result.id }
}

export type MySQLRolePage = z.infer<typeof roleAccess> & { id: string }

export async function loadMySQLRoleCatalog(connector: string, instance: string, database: string, account: string,
  previous: string | undefined, signal: AbortSignal): Promise<MySQLRolePage> {
  const result = await readDatabaseCatalog(connector + '/mysql-catalog/reads',
    { instance, view: 'mysql-role-access', database_name: database, filter: account, previous }, state, signal)
  if (result.status !== 'ready' || !('mysql_role_access' in result.page)) throw new Error(translate('mysql_inventory.roles_unavailable'))
  return { ...result.page, id: result.id }
}

export type MySQLObjectGrantPage = z.infer<typeof objectGrants> & { id: string }

export async function loadMySQLObjectGrants(connector: string, instance: string, database: string, account: string,
  previous: string | undefined, signal: AbortSignal): Promise<MySQLObjectGrantPage> {
  const result = await readDatabaseCatalog(connector + '/mysql-catalog/reads',
    { instance, view: 'mysql-object-grants', database_name: database, filter: account, previous }, state, signal)
  if (result.status !== 'ready' || !('mysql_object_grants' in result.page) ||
    result.page.mysql_object_grants.account !== account || result.page.mysql_object_grants.database !== database) {
    throw new Error(translate('mysql_inventory.object_grants_unavailable'))
  }
  return { ...result.page, id: result.id }
}
