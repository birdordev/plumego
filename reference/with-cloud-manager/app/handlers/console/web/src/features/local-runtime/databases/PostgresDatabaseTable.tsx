import type { z } from 'zod'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { postgresDatabase } from './postgres-schema'

const counts = new Intl.NumberFormat(consoleLocale)
const columns = [translate('ui.name'), translate('postgres_inventory.owner'), translate('postgres_inventory.accepts'),
  translate('postgres_inventory.active'), translate('postgres_inventory.limit')]

export function PostgresDatabaseTable({ databases }: { databases: z.infer<typeof postgresDatabase>[] }) {
  const rows = databases.map((db) => ({
    key: String(db.oid),
    cells: [db.name, db.owner, db.accepts_connections ? translate('postgres_inventory.allowed') : translate('postgres_inventory.blocked'),
      counts.format(db.connections), connectionLimit(db.connection_limit)],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}

function connectionLimit(value: number) {
  if (value === -2) return translate('postgres_inventory.invalid')
  if (value === -1) return translate('postgres_inventory.unlimited')
  return counts.format(value)
}
