import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { MySQLDatabaseTable } from './MySQLDatabaseTable'
import { loadMySQLCatalog, type MySQLCatalogPage } from './mysql-catalog-api'

export function MySQLCatalogPanel({ connector, instance }: { connector: string; instance: string }) {
  const [filter, setFilter] = useState('')
  const [result, setResult] = useState<{ page: MySQLCatalogPage; filter: string }>()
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
      const page = await loadMySQLCatalog(connector, instance, needle, previous, controller.signal)
      if (!controller.signal.aborted) setResult({ page, filter: needle })
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      pending.current = null
      if (!controller.signal.aborted) setLoading(false)
    }
  }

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
      <MySQLDatabaseTable databases={result.page.mysql_databases} />
      {result.page.more && <button type="button" disabled={loading} onClick={() => void load(result.filter, result.page.id)}>
        {translate('ui.next_page')}
      </button>}
    </>}
  </section>
}
