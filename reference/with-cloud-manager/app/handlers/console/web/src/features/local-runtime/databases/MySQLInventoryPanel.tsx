import { useState } from 'react'
import type { z } from 'zod'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import type { LocalOperation } from '../delivery/api'
import { dateText } from '../format'
import { MySQLCreatePanel } from './MySQLCreatePanel'
import { MySQLACLPanel } from './MySQLACLPanel'
import { MySQLCatalogPanel } from './MySQLCatalogPanel'
import { MySQLDatabaseTable } from './MySQLDatabaseTable'
import type { mysqlInventory } from './mysql-schema'

const counts = new Intl.NumberFormat(consoleLocale)

export function MySQLInventoryPanel({ resources, ...instanceProps }: {
  resources: LocalResource[]; current: boolean; connector: string; canManage: boolean; saved: (entry: LocalOperation) => void
}) {
  const instances = resources.flatMap(({ id, kind, name, mysql_inventory }) =>
    kind === 'mysql-instance' && mysql_inventory ? [{ id, name, inventory: mysql_inventory }] : [])
  if (!instances.length) return null
  return <section>
    <h3>{translate('mysql_inventory.title')}</h3>
    {instances.map(({ id, name, inventory }) =>
      <MySQLInstance key={id + (inventory.generation ?? '')} name={name} inventory={inventory} {...instanceProps} />)}
  </section>
}

function MySQLInstance({ name, inventory, current, connector, canManage, saved }: {
  name: string; inventory: z.infer<typeof mysqlInventory>; current: boolean; connector: string
  canManage: boolean; saved: (entry: LocalOperation) => void
}) {
  const [catalogOpen, setCatalogOpen] = useState(false)
  const age = Date.now() - Date.parse(inventory.checked_at)
  const stale = !current || age < 0 || age >= 120_000
  const instance = inventory.status === 'observed' ? inventory.instance : undefined
  const plans = inventory.status === 'observed' ? inventory.create_plans : undefined
  const aclPlans = inventory.status === 'observed' ? inventory.acl_plans : undefined
  const grantDatabases = inventory.status === 'observed' ? inventory.grant_databases : undefined
  const canBrowse = !!instance && !stale && !!inventory.generation
  return <section>
    <h4>{name}</h4>
    <p>{translate('mysql_inventory.checked_at', dateText(inventory.checked_at))}</p>
    {stale && <p role="status">{translate('protection_status.stale')}</p>}
    {!instance ? <p role="status">{translate('mysql_inventory.unavailable')}</p> : <>
      <p>{translate('mysql_inventory.summary', instance.version, instance.super_read_only ? translate('mysql_inventory.super_read_only')
        : instance.read_only ? translate('mysql_inventory.read_only') : translate('mysql_inventory.read_write'))}</p>
      <p>{translate('mysql_inventory.coverage', counts.format(instance.databases.length), counts.format(instance.database_count))}</p>
      {canManage && plans?.length ? <MySQLCreatePanel target={connector} current={!stale} plans={plans} saved={saved} /> : null}
      {canManage && aclPlans?.length ? <MySQLACLPanel target={connector} current={!stale} plans={aclPlans} saved={saved} /> : null}
      {canBrowse && <button type="button" aria-expanded={catalogOpen} onClick={() => setCatalogOpen(!catalogOpen)}>
        {translate('mysql_inventory.full_catalog')}
      </button>}
      {canBrowse && catalogOpen
        ? <MySQLCatalogPanel connector={connector} instance={name} grantDatabases={grantDatabases}
          roleAccounts={inventory.status === 'observed' ? inventory.role_accounts : undefined}
          objectCatalog={inventory.status === 'observed' ? inventory.object_grant_catalog : undefined} />
        : instance.databases.length > 0 && <MySQLDatabaseTable databases={instance.databases} />}
    </>}
  </section>
}
