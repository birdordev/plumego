import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { PostgresDatabaseTable } from './PostgresDatabaseTable'
import { loadPostgresCatalog, type PostgresCatalogPage } from './postgres-catalog-api'

export function PostgresCatalogPanel({ connector, instance }: { connector: string; instance: string }) {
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
      const page = await loadPostgresCatalog(connector, instance, needle, previous, controller.signal)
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
      <label>{translate('postgres_inventory.filter')}
        <input type="search" value={filter} onChange={(event) => setFilter(event.currentTarget.value)} />
      </label>
      <button type="submit" disabled={loading || new TextEncoder().encode(filter.trim()).length > 256}>{translate('postgres_inventory.search')}</button>
    </form>
    {loading ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {result ? <>
      <PostgresDatabaseTable databases={result.page.databases} />
      {result.page.more ? <button type="button" disabled={loading}
        onClick={() => void load(result.filter, result.page.id)}>{translate('ui.next_page')}</button> : null}
    </> : null}
  </section>
}
