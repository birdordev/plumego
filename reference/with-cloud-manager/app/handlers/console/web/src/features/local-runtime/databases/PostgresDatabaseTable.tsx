import type { z } from 'zod'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { postgresDatabase } from './postgres-schema'

const counts = new Intl.NumberFormat(consoleLocale)
const columns = [translate('ui.name'), translate('postgres_inventory.owner'), translate('postgres_inventory.accepts'),
  translate('postgres_inventory.active'), translate('postgres_inventory.limit')]

type Database = z.infer<typeof postgresDatabase>

export function PostgresDatabaseTable({ databases, openGrants }: { databases: Database[]; openGrants?: (db: Database) => void }) {
  const rows = databases.map((db) => ({
    key: String(db.oid),
    cells: [db.name, db.owner, db.accepts_connections ? translate('postgres_inventory.allowed') : translate('postgres_inventory.blocked'),
      counts.format(db.connections), connectionLimit(db.connection_limit),
      ...(openGrants ? [<button type="button" aria-label={translate('postgres_access.open_named_grants', db.name)}
        onClick={() => openGrants(db)}>{translate('postgres_access.grants')}</button>] : [])],
  }))
  return <ConsoleTable columns={openGrants ? [...columns, translate('postgres_access.grants')] : columns} rows={rows} />
}

function connectionLimit(value: number) {
  if (value === -2) return translate('postgres_inventory.invalid')
  if (value === -1) return translate('postgres_inventory.unlimited')
  return counts.format(value)
}
