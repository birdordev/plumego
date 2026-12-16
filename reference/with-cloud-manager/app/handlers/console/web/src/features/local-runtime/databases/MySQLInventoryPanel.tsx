import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import { dateText } from '../format'

const counts = new Intl.NumberFormat(consoleLocale)

export function MySQLInventoryPanel({ resources, current }: { resources: LocalResource[]; current: boolean }) {
  const instances = resources.flatMap(({ id, kind, name, mysql_inventory }) =>
    kind === 'mysql-instance' && mysql_inventory ? [{ id, name, inventory: mysql_inventory }] : [])
  if (!instances.length) return null
  return <section>
    <h3>{translate('mysql_inventory.title')}</h3>
    {instances.map(({ id, name, inventory }) => {
      const age = Date.now() - Date.parse(inventory.checked_at)
      const stale = !current || age < 0 || age >= 120_000
      const instance = inventory.status === 'observed' ? inventory.instance : undefined
      return <section key={id}>
        <h4>{name}</h4>
        <p>{translate('mysql_inventory.checked_at', dateText(inventory.checked_at))}</p>
        {stale && <p role="status">{translate('protection_status.stale')}</p>}
        {!instance ? <p role="status">{translate('mysql_inventory.unavailable')}</p> : <>
          <p>{translate('mysql_inventory.summary', instance.version, instance.super_read_only ? translate('mysql_inventory.super_read_only')
            : instance.read_only ? translate('mysql_inventory.read_only') : translate('mysql_inventory.read_write'))}</p>
          <p>{translate('mysql_inventory.coverage', counts.format(instance.databases.length),
            counts.format(instance.database_count))}</p>
          {instance.databases.length > 0 && <ConsoleTable columns={[
            translate('mysql_inventory.database'), translate('mysql_inventory.charset'), translate('mysql_inventory.collation'),
          ]} rows={instance.databases.map((database) => ({
            key: database.name, cells: [<bdi>{database.name}</bdi>, database.charset, database.collation],
          }))} />}
        </>}
      </section>
    })}
  </section>
}
