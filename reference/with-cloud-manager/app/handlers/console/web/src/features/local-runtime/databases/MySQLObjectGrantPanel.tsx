import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { loadMySQLObjectGrants } from './mysql-catalog-api'
import { useMySQLCatalogSearch } from './useMySQLCatalogSearch'

export function MySQLObjectGrantPanel({ connector, instance, database, account }: {
  connector: string; instance: string; database: string; account: string
}) {
  const { result, loading, error, load } = useMySQLCatalogSearch((identity, previous, signal) =>
    loadMySQLObjectGrants(connector, instance, database, identity, previous, signal))
  const page = result?.page
  return <section>
    <h5>{translate('mysql_inventory.object_grants_for_account', account, database)}</h5>
    <p>{translate('mysql_inventory.object_grants_scope')}</p>
    <button type="button" disabled={loading} onClick={() => void load(account)}>{translate('mysql_inventory.query_objects')}</button>
    {loading && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {error && <p role="alert">{error}</p>}
    {page && <>
      <ConsoleTable columns={[
        translate('ui.resource_type'), translate('mysql_inventory.object_name'), translate('mysql_inventory.grantee'),
        translate('mysql_inventory.role_activation'), translate('mysql_inventory.privileges'),
      ]} rows={page.mysql_object_grants.entries.map((entry) => ({
        key: JSON.stringify([entry.kind, entry.object, entry.column, entry.user, entry.host]),
        cells: [
          objectKind[entry.kind](),
          <bdi>{entry.column ? entry.object + '.' + entry.column : entry.object}</bdi>,
          <><bdi>{entry.user}@{entry.host}</bdi>
            {entry.via_mandatory && <> <small>{translate('mysql_inventory.membership_via_mandatory')}</small></>}
          </>,
          entry.direct ? translate('mysql_inventory.direct_account')
            : entry.active_on_login ? translate('mysql_inventory.active_on_login') : translate('mysql_inventory.activation_available'),
          <>{entry.privileges.join(', ')}
            {entry.grant_option && <> <small>{translate('mysql_inventory.grant_option')}</small></>}
          </>,
        ],
      }))} />
      {page.more && <button type="button" disabled={loading} onClick={() => void load(account, page.id)}>
        {translate('ui.next_page')}
      </button>}
    </>}
  </section>
}

const objectKind = {
  table: () => translate('mysql_inventory.object_table'),
  column: () => translate('mysql_inventory.object_column'),
  function: () => translate('mysql_inventory.object_function'),
  procedure: () => translate('mysql_inventory.object_procedure'),
}
