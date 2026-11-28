import { translate } from '../../../shared/i18n/runtime'
import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { readAllocation } from './api'
import type { Allocation, AllocationQuery } from './schema'

type Result = { state: 'idle' | 'loading' } | { state: 'ready'; value: Allocation } | { state: 'error'; message: string }

export function useAllocation(base: string) {
  const [result, setResult] = useState<Result>({ state: 'idle' })
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [base])

  function rejectQuery() {
    active.current?.abort()
    setResult({ state: 'error', message: translate('ui.check_the_accounts_the_period_and_the_version_fill_in_the_billing') })
  }

  async function load(key: AllocationQuery) {
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    const { signal } = controller
    setResult({ state: 'loading' })
    try {
      const value = await readAllocation(base, key, signal)
      if (!signal.aborted) setResult({ state: 'ready', value })
    } catch (error) {
      if (!signal.aborted) setResult({
        state: 'error', message: error instanceof ConsoleRequestError && error.status === 404
          ? translate('ui.there_was_no_corresponding_assessment_results_for_the_bill_versio') : requestErrorMessage(error),
      })
    } finally {
      if (active.current === controller) active.current = undefined
    }
  }

  return { result, load, rejectQuery }
}
