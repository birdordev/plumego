import { useState } from 'react'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import { dateText } from '../format'
import type { z } from 'zod'
import type { postgresInventory } from './postgres-schema'

type Inventory = z.infer<typeof postgresInventory>
const counts = new Intl.NumberFormat(consoleLocale)
const columns = [translate('ui.name'), translate('postgres_inventory.owner'), translate('postgres_inventory.accepts'),
  translate('postgres_inventory.active'), translate('postgres_inventory.limit')]

export function PostgresInventoryPanel({ resources, current }: { resources: LocalResource[]; current: boolean }) {
  const [filter, setFilter] = useState('')
  const query = filter.trim().toLocaleLowerCase(consoleLocale)
  const instances = resources.flatMap((item) => item.kind === 'postgres-instance' && item.postgres_inventory
    ? [{ ...item, inventory: item.postgres_inventory }] : [])
  if (!instances.length) return null
  return <section>
    <h3>{translate('postgres_inventory.title')}</h3>
    <label>{translate('postgres_inventory.filter')}
      <input type="search" value={filter} onChange={(event) => setFilter(event.currentTarget.value)} />
    </label>
    {instances.map(({ id, name, inventory }) => <PostgresInstance key={id} name={name} inventory={inventory} current={current} query={query} />)}
  </section>
}

function PostgresInstance({ name, inventory, current, query }: { name: string; inventory: Inventory; current: boolean; query: string }) {
  const age = Date.now() - Date.parse(inventory.checked_at)
  const stale = !current || age < 0 || age >= 120_000
  const instance = inventory.status === 'observed' ? inventory.instance : undefined
  const rows = instance?.databases.filter((db) => !query ||
    [db.name, db.owner].some((value) => value.toLocaleLowerCase(consoleLocale).includes(query))).map((db) => ({
      key: String(db.oid),
      cells: [db.name, db.owner, db.accepts_connections ? translate('postgres_inventory.allowed') : translate('postgres_inventory.blocked'),
        counts.format(db.connections), connectionLimit(db.connection_limit)],
    })) ?? []
  return <section>
    <h4>{name}</h4>
    <p>{translate('postgres_inventory.checked_at', dateText(inventory.checked_at))}</p>
    {stale ? <p role="status">{translate('protection_status.stale')}</p> : null}
    {!instance ? <p role="status">{translate('postgres_inventory.unavailable')}</p> : <>
      <p>{translate('postgres_inventory.summary', displayVersion(instance.version_number),
        instance.standby ? translate('postgres_inventory.standby') : translate('postgres_inventory.primary'))}</p>
      {instance.database_count > instance.databases.length
        ? <p>{translate('postgres_inventory.partial', counts.format(instance.databases.length), counts.format(instance.database_count))}</p> : null}
      <ConsoleTable columns={columns} rows={rows} />
    </>}
  </section>
}

function connectionLimit(value: number) {
  if (value === -2) return translate('postgres_inventory.invalid')
  if (value === -1) return translate('postgres_inventory.unlimited')
  return counts.format(value)
}

function displayVersion(version: number) {
  return [Math.floor(version / 10_000), version % 10_000].join('.')
}
