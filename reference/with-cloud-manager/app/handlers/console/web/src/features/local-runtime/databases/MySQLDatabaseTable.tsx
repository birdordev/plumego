import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import type { z } from 'zod'
import type { mysqlDatabase } from './mysql-schema'

export function MySQLDatabaseTable({ databases, grantDatabases, openGrants }: {
  databases: z.infer<typeof mysqlDatabase>[]; grantDatabases?: string[]; openGrants?: (name: string) => void
}) {
  return <ConsoleTable columns={[
    translate('mysql_inventory.database'), translate('mysql_inventory.charset'), translate('mysql_inventory.collation'),
    ...(openGrants ? [translate('ui.operation')] : []),
  ]} rows={databases.map((database) => ({
    key: database.name, cells: [<bdi>{database.name}</bdi>, database.charset, database.collation,
      ...(openGrants ? [grantDatabases?.includes(database.name)
        ? <button type="button" onClick={() => openGrants(database.name)}>{translate('mysql_inventory.open_grants', database.name)}</button>
        : null] : []),
    ],
  }))} />
}
