import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import type { z } from 'zod'
import type { mysqlDatabase } from './mysql-schema'

export function MySQLDatabaseTable({ databases }: { databases: z.infer<typeof mysqlDatabase>[] }) {
  return <ConsoleTable columns={[
    translate('mysql_inventory.database'), translate('mysql_inventory.charset'), translate('mysql_inventory.collation'),
  ]} rows={databases.map((database) => ({
    key: database.name, cells: [<bdi>{database.name}</bdi>, database.charset, database.collation],
  }))} />
}
