import { useState } from 'react'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { MySQLObjectGrantPanel } from './MySQLObjectGrantPanel'
import { loadMySQLRoleCatalog } from './mysql-catalog-api'
import { useMySQLCatalogSearch } from './useMySQLCatalogSearch'

const membershipList = new Intl.ListFormat(consoleLocale)

export function MySQLRolePanel({ connector, instance, database, accounts, objectCatalog }: {
  connector: string; instance: string; database: string; accounts: string[]; objectCatalog?: boolean
}) {
  const [showObjects, setShowObjects] = useState(false)
  const [selection, setSelection] = useState('')
  const account = accounts.includes(selection) ? selection : accounts[0]
  const { result, loading, error, load } = useMySQLCatalogSearch((identity, previous, signal) =>
    loadMySQLRoleCatalog(connector, instance, database, identity, previous, signal))
  const visible = result?.filter === account ? result.page : undefined
  const access = visible?.mysql_role_access

  return <section>
    <h5>{translate('mysql_inventory.role_access_for_database', database)}</h5>
    <p>{translate('mysql_inventory.role_access_scope')}</p>
    <form className="row-actions" onSubmit={(event) => { event.preventDefault(); void load(account) }}>
      <label>{translate('mysql_inventory.grantee')}
        <select value={account} onChange={(event) => setSelection(event.currentTarget.value)}>
          {accounts.map((value) => <option key={value}>{value}</option>)}
        </select>
      </label>
      <button type="submit" disabled={loading}>{translate('mysql_inventory.query_roles')}</button>
      {objectCatalog && <button type="button" aria-expanded={showObjects} onClick={() => setShowObjects(!showObjects)}>
        {translate('mysql_inventory.object_grants')}
      </button>}
    </form>
    {objectCatalog && showObjects &&
      <MySQLObjectGrantPanel key={account} connector={connector} instance={instance} database={database} account={account} />}
    {loading && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {error && <p role="alert">{error}</p>}
    {access && <>
      <p>{translate('mysql_inventory.direct_privileges', access.direct.privileges.join(', ') || translate('mysql_inventory.no_direct_privileges'))}</p>
      {access.direct_global && <dl>
        <dt>{translate('mysql_inventory.global_static_privileges')}</dt>
        <dd>{access.direct_global.privileges.join(', ') || translate('mysql_inventory.no_direct_privileges')}
          {access.direct_global.grant_option && <> <small>{translate('mysql_inventory.grant_option')}</small></>}
        </dd>
        <dt>{translate('mysql_inventory.global_restricted')}</dt>
        <dd>{access.direct_global.restricted.join(', ') || translate('mysql_inventory.no_direct_privileges')}</dd>
      </dl>}
      {access.mandatory_roles_configured && !access.mandatory_roles_analyzed &&
        <p role="status">{translate('mysql_inventory.mandatory_roles')}</p>}
      <ConsoleTable columns={[
        translate('mysql_inventory.role_account'), translate('mysql_inventory.role_membership'),
        translate('mysql_inventory.role_activation'), translate('mysql_inventory.privileges'),
        ...(access.direct_global ? [translate('mysql_inventory.global_static_privileges'), translate('mysql_inventory.global_restricted')] : []),
      ]} rows={access.roles.map((role) => ({
        key: JSON.stringify([role.user, role.host]),
        cells: [
          <bdi>{role.user}@{role.host}</bdi>,
          membershipList.format([
            ...(role.direct_membership ? [translate('mysql_inventory.membership_direct')] : []),
            ...(role.mandatory ? [translate('mysql_inventory.membership_mandatory')]
              : role.via_mandatory ? [translate('mysql_inventory.membership_via_mandatory')]
                : !role.direct_membership ? [translate('mysql_inventory.membership_nested')] : []),
          ]),
          role.active_on_login ? translate('mysql_inventory.active_on_login') : translate('mysql_inventory.activation_available'),
          role.privileges.join(', '),
          ...(access.direct_global ? [
            <>{role.global?.privileges.join(', ')}
              {role.global?.grant_option && <> <small>{translate('mysql_inventory.grant_option')}</small></>}
            </>,
            role.global?.restricted.join(', '),
          ] : []),
        ],
      }))} />
      {visible?.more && <button type="button" disabled={loading} onClick={() => void load(account, visible.id)}>
        {translate('ui.next_page')}
      </button>}
    </>}
  </section>
}
