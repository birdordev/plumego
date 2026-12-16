import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { loadMySQLGrantCatalog } from './mysql-catalog-api'
import { useMySQLCatalogSearch } from './useMySQLCatalogSearch'

export function MySQLGrantPanel({ connector, instance, database, close }: {
  connector: string; instance: string; database: string; close: () => void
}) {
  const { filter, setFilter, result, loading, error, load } = useMySQLCatalogSearch((needle, previous, signal) =>
    loadMySQLGrantCatalog(connector, instance, database, needle, previous, signal))

  return <section>
    <h5>{translate('mysql_inventory.grants_title', database)}</h5>
    <p>{translate('mysql_inventory.grants_scope')}</p>
    <button type="button" onClick={close}>{translate('mysql_inventory.close_grants')}</button>
    <form className="row-actions" onSubmit={(event) => { event.preventDefault(); void load(filter.trim()) }}>
      <label>{translate('mysql_inventory.grants_filter')}
        <input type="search" value={filter} onChange={(event) => setFilter(event.currentTarget.value)} />
      </label>
      <button type="submit" disabled={loading || new TextEncoder().encode(filter.trim()).length > 256}>
        {translate('mysql_inventory.search_grants')}
      </button>
    </form>
    {loading && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {error && <p role="alert">{error}</p>}
    {result && <>
      <ConsoleTable columns={[translate('mysql_inventory.grantee'), translate('mysql_inventory.grantee_host'),
        translate('mysql_inventory.privileges'), translate('mysql_inventory.grant_option')]}
      rows={result.page.mysql_grants.map(({ user, host, privileges, grant_option }) => ({
        key: JSON.stringify([user, host]),
        cells: [<bdi>{user || translate('mysql_inventory.anonymous')}</bdi>, <bdi>{host}</bdi>,
          privileges.join(', '), grant_option ? translate('mysql_inventory.grantable') : translate('mysql_inventory.not_grantable')],
      }))} />
      {result.page.more && <button type="button" disabled={loading} onClick={() => void load(result.filter, result.page.id)}>
        {translate('ui.next_page')}
      </button>}
    </>}
  </section>
}
