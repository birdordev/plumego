import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { PostgresDatabaseTable } from './PostgresDatabaseTable'
import { PostgresGrantTable, PostgresRoleTable } from './PostgresAccessTable'
import { PostgresMembershipTable, PostgresEffectiveTable } from './PostgresAccessDetailsTable'
import { loadPostgresCatalog, type CatalogSelection, type PostgresCatalogPage } from './postgres-catalog-api'

export function PostgresCatalogPanel({ connector, instance, access, details }: { connector: string; instance: string; access: boolean; details: boolean }) {
  const [selection, select] = useState<CatalogSelection>({ view: 'databases' })
  const database = 'database_oid' in selection ? selection : undefined
  return <section>
    {access ? <div className="row-actions">
      <button type="button" aria-pressed={selection.view === 'databases'} onClick={() => select({ view: 'databases' })}>{translate('postgres_access.databases')}</button>
      <button type="button" aria-pressed={selection.view === 'roles'} onClick={() => select({ view: 'roles' })}>{translate('postgres_access.roles')}</button>
      {details ? <button type="button" aria-pressed={selection.view === 'memberships'}
        onClick={() => select({ view: 'memberships' })}>{translate('postgres_access.memberships')}</button> : null}
    </div> : null}
    {database ? <>
      <h5>{database.view === 'grants' ? translate('postgres_access.database_grants', database.database_name)
        : translate('postgres_access.database_effective', database.database_name)}</h5>
      {details ? <button type="button" onClick={() => select({ ...database, view: database.view === 'grants' ? 'effective' : 'grants' })}>
        {database.view === 'grants' ? translate('postgres_access.effective') : translate('postgres_access.grants')}
      </button> : null}
    </> : null}
    <PostgresCatalogSearch key={selection.view + (database?.database_oid ?? '')}
      connector={connector} instance={instance} selection={selection}
      select={access ? select : undefined} />
  </section>
}

function PostgresCatalogSearch({ connector, instance, selection, select }: {
  connector: string; instance: string; selection: CatalogSelection; select?: (selection: CatalogSelection) => void
}) {
  const [filter, setFilter] = useState('')
  const [result, setResult] = useState<{ page: PostgresCatalogPage; filter: string }>()
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef<AbortController | null>(null)
  useEffect(() => () => pending.current?.abort(), [])

  async function load(needle: string, previous?: string) {
    if (pending.current) return
    const controller = new AbortController()
    pending.current = controller
    setLoading(true)
    setError('')
    if (!previous) setResult(undefined)
    try {
      const page = await loadPostgresCatalog(connector, instance, selection, needle, previous, controller.signal)
      if (!controller.signal.aborted) setResult({ page, filter: needle })
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      pending.current = null
      if (!controller.signal.aborted) setLoading(false)
    }
  }

  return <section>
    <form className="row-actions" onSubmit={(event) => {
      event.preventDefault()
      void load(filter.trim())
    }}>
      <label>{catalogFilterLabel[selection.view]}
        <input type="search" value={filter} onChange={(event) => setFilter(event.currentTarget.value)} />
      </label>
      <button type="submit" disabled={loading || new TextEncoder().encode(filter.trim()).length > 256}>{translate('postgres_inventory.search')}</button>
    </form>
    {loading ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {result ? <>
      {result.page.databases ? <PostgresDatabaseTable databases={result.page.databases} openGrants={select
        ? (db) => select({ view: 'grants', database_oid: db.oid, database_name: db.name }) : undefined} /> : null}
      {'roles' in result.page ? <PostgresRoleTable roles={result.page.roles} /> : null}
      {'grants' in result.page ? <PostgresGrantTable grants={result.page.grants} /> : null}
      {'memberships' in result.page ? <PostgresMembershipTable memberships={result.page.memberships} /> : null}
      {'effective' in result.page ? <PostgresEffectiveTable entries={result.page.effective} /> : null}
      {result.page.more ? <button type="button" disabled={loading}
        onClick={() => void load(result.filter, result.page.id)}>{translate('ui.next_page')}</button> : null}
    </> : null}
  </section>
}

const catalogFilterLabel = {
  databases: translate('postgres_inventory.filter'),
  roles: translate('postgres_access.filter_roles'),
  grants: translate('postgres_access.filter_grants'),
  memberships: translate('postgres_access.filter_memberships'),
  effective: translate('postgres_access.filter_roles'),
}
