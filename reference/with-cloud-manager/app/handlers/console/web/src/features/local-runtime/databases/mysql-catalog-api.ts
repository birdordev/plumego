import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { translate } from '@/shared/i18n/runtime'
import { readDatabaseCatalog } from './database-catalog-read'
import { mysqlDatabase } from './mysql-schema'

const page = z.strictObject({
  databases: z.null(),
  mysql_databases: z.array(mysqlDatabase).max(50),
  more: z.boolean(),
}).refine((result) => !result.more || result.mysql_databases.length === 50)

const state = z.discriminatedUnion('status', [
  z.strictObject({ id: z.string(), expires_at: time, status: z.enum(['pending', 'claimed', 'unavailable']) }),
  z.strictObject({ id: z.string(), expires_at: time, status: z.literal('ready'), page }),
])

export type MySQLCatalogPage = z.infer<typeof page> & { id: string }

export async function loadMySQLCatalog(connector: string, instance: string, filter: string, previous: string | undefined,
  signal: AbortSignal): Promise<MySQLCatalogPage> {
  const result = await readDatabaseCatalog(connector + '/mysql-catalog/reads', { instance, filter, previous }, state, signal)
  if (result.status !== 'ready') throw new Error(translate('mysql_inventory.catalog_unavailable'))
  return { ...result.page, id: result.id }
}
