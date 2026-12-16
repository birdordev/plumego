import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'

export function useMySQLCatalogSearch<Page>(query: (needle: string, previous: string | undefined, signal: AbortSignal) => Promise<Page>) {
  const [filter, setFilter] = useState('')
  const [result, setResult] = useState<{ page: Page; filter: string }>()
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
      const page = await query(needle, previous, controller.signal)
      if (!controller.signal.aborted) setResult({ page, filter: needle })
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      pending.current = null
      if (!controller.signal.aborted) setLoading(false)
    }
  }

  return { filter, setFilter, result, loading, error, load }
}
