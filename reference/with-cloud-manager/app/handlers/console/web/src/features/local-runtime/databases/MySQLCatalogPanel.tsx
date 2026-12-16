import { useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { MySQLRolePanel } from './MySQLRolePanel'
import { MySQLGrantPanel } from './MySQLGrantPanel'
import { MySQLDatabaseTable } from './MySQLDatabaseTable'
import { loadMySQLCatalog } from './mysql-catalog-api'
import { useMySQLCatalogSearch } from './useMySQLCatalogSearch'

export function MySQLCatalogPanel({ connector, instance, grantDatabases, roleAccounts, objectCatalog }: {
  connector: string; instance: string; grantDatabases?: string[]; roleAccounts?: string[]; objectCatalog?: boolean
}) {
  const [selected, select] = useState('')
  const [rolesOpen, setRolesOpen] = useState(false)
  const database = grantDatabases?.includes(selected) ? selected : ''
  return <section>
    {database && <section>
      {roleAccounts?.length ? <button type="button" aria-expanded={rolesOpen} onClick={() => setRolesOpen(!rolesOpen)}>
        {translate('mysql_inventory.role_access')}
      </button> : null}
      {rolesOpen && !!roleAccounts?.length &&
        <MySQLRolePanel key={'roles-' + database} connector={connector} instance={instance} database={database} accounts={roleAccounts} objectCatalog={objectCatalog} />}
      <MySQLGrantPanel key={'grants-' + database} connector={connector} instance={instance} database={database}
        close={() => { select(''); setRolesOpen(false) }} />
    </section>}
    <MySQLCatalogSearch connector={connector} instance={instance} grantDatabases={grantDatabases}
      openGrants={grantDatabases?.length ? select : undefined} />
  </section>
}

function MySQLCatalogSearch({ connector, instance, grantDatabases, openGrants }: {
  connector: string; instance: string; grantDatabases?: string[]; openGrants?: (name: string) => void
}) {
  const { filter, setFilter, result, loading, error, load } = useMySQLCatalogSearch((needle, previous, signal) =>
    loadMySQLCatalog(connector, instance, needle, previous, signal))

  return <section>
    <form className="row-actions" onSubmit={(event) => { event.preventDefault(); void load(filter.trim()) }}>
      <label>{translate('mysql_inventory.filter')}
        <input type="search" value={filter} onChange={(event) => setFilter(event.currentTarget.value)} />
      </label>
      <button type="submit" disabled={loading || new TextEncoder().encode(filter.trim()).length > 256}>
        {translate('mysql_inventory.search')}
      </button>
    </form>
    {loading && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {error && <p role="alert">{error}</p>}
    {result && <>
      <MySQLDatabaseTable databases={result.page.mysql_databases} grantDatabases={grantDatabases} openGrants={openGrants} />
      {result.page.more && <button type="button" disabled={loading} onClick={() => void load(result.filter, result.page.id)}>
        {translate('ui.next_page')}
      </button>}
    </>}
  </section>
}
