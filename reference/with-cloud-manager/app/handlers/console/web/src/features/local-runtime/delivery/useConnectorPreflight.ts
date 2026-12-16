import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from './api'
import type { ConnectorPreflight, defineConnectorPreflight, PreflightRequest } from './connector-preflight-api'

type API = Omit<ReturnType<typeof defineConnectorPreflight>, 'targets'>
const expired = (state: ConnectorPreflight) => Date.parse(state.expires_at) <= Date.now()

export function useConnectorPreflight(connector: string, api: API, saved: (entry: LocalOperation) => void) {
  const [state, setState] = useState<ConnectorPreflight>()
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const [unconfirmed, setUnconfirmed] = useState(false)
  const [, tick] = useState(0)
  const active = useRef<AbortController | null>(null)
  const attempt = useRef<{ key: string; input: PreflightRequest } | null>(null)
  const stale = !!state && expired(state)
  const waiting = !stale && (state?.status === 'pending' || state?.status === 'claimed')

  useEffect(() => () => active.current?.abort(), [])
  useEffect(() => {
    if (!state || stale) return
    const deadline = Date.parse(state.expires_at)
    const update = () => tick((n) => n + 1)
    let timer: number
    function schedule() {
      const remaining = deadline - Date.now()
      if (remaining <= 0) update()
      else timer = window.setTimeout(schedule, Math.min(remaining, 2_147_483_647))
    }
    schedule()
    window.addEventListener('pageshow', update)
    document.addEventListener('visibilitychange', update)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('pageshow', update)
      document.removeEventListener('visibilitychange', update)
    }
  }, [state, stale])

  const { status } = api
  useEffect(() => {
    if (!waiting || !state || error) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      if (expired(state)) return
      status(connector, state.id, controller.signal).then((result) => {
        if (!controller.signal.aborted) setState(result)
      }, (failure: unknown) => {
        if (!controller.signal.aborted) setError(requestErrorMessage(failure))
      })
    }, 1250)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [status, connector, error, state, waiting])

  function reset() {
    if (active.current || unconfirmed) return
    setState(undefined)
    setError('')
    attempt.current = null
  }

  async function perform(work: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setRunning(true)
    setError('')
    try {
      await work(controller.signal)
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      if (!controller.signal.aborted) setRunning(false)
    }
  }

  async function prepare(build: () => Omit<PreflightRequest, 'id'>) {
    if (unconfirmed) return
    if (waiting) {
      setError('')
      return
    }
    await perform(async (signal) => {
      const fields = build()
      const key = JSON.stringify(fields)
      const input = !state && attempt.current?.key === key ? attempt.current.input : { ...fields, id: crypto.randomUUID() }
      attempt.current = { key, input }
      setState(undefined)
      const result = await api.preflight(connector, input, signal)
      if (!signal.aborted) setState(result)
    })
  }

  async function submit() {
    if (!state?.plan) return
    const { id, plan } = state
    await perform(async (signal) => {
      if (!unconfirmed) {
        if (expired(state)) {
          tick((n) => n + 1)
          return
        }
        let operation: LocalOperation
        try {
          operation = await api.submit(connector, id, plan.sha256, signal)
        } catch (failure) {
          signal.throwIfAborted()
          if (failure instanceof ConsoleRequestError && failure.status < 500 && failure.status !== 408) throw failure
          setUnconfirmed(true)
          throw failure
        }
        if (!signal.aborted) saved(operation)
        return
      }
      // 结果未知时只读原操作，过期后仍允许核对，不能自动重发写入。
      try {
        const operation = await api.reconcile(connector, id, plan.sha256, signal)
        if (!signal.aborted) {
          setUnconfirmed(false)
          saved(operation)
        }
      } catch (failure) {
        signal.throwIfAborted()
        if (!(failure instanceof ConsoleRequestError && failure.status === 404)) throw failure
        setUnconfirmed(false)
        throw new Error(translate('delivery.preflight_not_found', id), { cause: failure })
      }
    })
  }

  return { state, waiting, error, running, unconfirmed, stale, reset, prepare, submit }
}
