import { useState } from 'react'
import { PostgresDatabaseTable } from './PostgresDatabaseTable'
import { PostgresRolePlanPanel } from './PostgresRolePlanPanel'
import type { LocalOperation } from '../delivery/api'
import { PostgresCatalogPanel } from './PostgresCatalogPanel'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import { dateText } from '../format'
import type { z } from 'zod'
import type { postgresInventory } from './postgres-schema'

type Inventory = z.infer<typeof postgresInventory>
const counts = new Intl.NumberFormat(consoleLocale)
export function PostgresInventoryPanel({ resources, current, connector, canManage, saved }: {
  resources: LocalResource[]; current: boolean; connector: string; canManage: boolean; saved: (operation: LocalOperation) => void
}) {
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
    {instances.map(({ id, name, inventory }) => <PostgresInstance key={id + (inventory.generation ?? "")} connector={connector} name={name} inventory={inventory} current={current} query={query} canManage={canManage} saved={saved} />)}
  </section>
}

function PostgresInstance({ connector, name, inventory, current, query, canManage, saved }: {
  connector: string; name: string; inventory: Inventory; current: boolean; query: string; canManage: boolean; saved: (operation: LocalOperation) => void
}) {
  const age = Date.now() - Date.parse(inventory.checked_at)
  const stale = !current || age < 0 || age >= 120_000
  const instance = inventory.status === 'observed' ? inventory.instance : undefined
  const plans = inventory.status === 'observed' ? inventory.role_plans ?? [] : []
  const memberships = inventory.status === 'observed' ? inventory.membership_plans ?? [] : []
  const databaseACL = inventory.status === 'observed' ? inventory.database_acl_plans ?? [] : []
  const [catalog, showCatalog] = useState(false)
  const databases = instance?.databases.filter((db) => !query ||
    [db.name, db.owner].some((value) => value.toLocaleLowerCase(consoleLocale).includes(query))) ?? []
  return <section>
    <h4>{name}</h4>
    <p>{translate('postgres_inventory.checked_at', dateText(inventory.checked_at))}</p>
    {stale ? <p role="status">{translate('protection_status.stale')}</p> : null}
    {!instance ? <p role="status">{translate('postgres_inventory.unavailable')}</p> : <>
      <p>{translate('postgres_inventory.summary', displayVersion(instance.version_number),
        instance.standby ? translate('postgres_inventory.standby') : translate('postgres_inventory.primary'))}</p>
      {instance.database_count > instance.databases.length
        ? <p>{translate('postgres_inventory.partial', counts.format(instance.databases.length), counts.format(instance.database_count))}</p> : null}
      {canManage && (plans.length || memberships.length || databaseACL.length)
        ? <PostgresRolePlanPanel target={connector} plans={plans} memberships={memberships} databaseACL={databaseACL} current={!stale} saved={saved} /> : null}
      {!stale && inventory.generation ? <button type="button" aria-expanded={catalog}
        onClick={() => showCatalog((open) => !open)}>{translate('postgres_inventory.full_catalog')}</button> : null}
      {!stale && inventory.generation && catalog
        ? <PostgresCatalogPanel key={String(inventory.access_catalog === true) + String(inventory.access_details === true)} connector={connector} instance={name} access={inventory.access_catalog === true} details={inventory.access_details === true} />
        : <PostgresDatabaseTable databases={databases} />}
    </>}
  </section>
}

function displayVersion(version: number) {
  return [Math.floor(version / 10_000), version % 10_000].join('.')
}
