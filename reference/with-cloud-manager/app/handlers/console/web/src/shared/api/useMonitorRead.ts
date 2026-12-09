import { useEffect, useState } from 'react'
import { ConsoleRequestError } from '@/shared/api/requests'

export function useMonitorRead<T>(path: string, read: (path: string, signal: AbortSignal) => Promise<T>, period: number, revision = 0,
  complete?: (data: T) => boolean) {
  const [snapshot, setSnapshot] = useState<{ path: string; data?: T; failed?: boolean; error?: unknown }>()
  useEffect(() => {
    if (!path) return
    const stop = new AbortController()
    let timer = 0
    async function refresh(force: boolean) {
      if (force || !document.hidden) {
        try {
          const data = await read(path, stop.signal)
          if (!stop.signal.aborted) setSnapshot({ path, data })
          if (complete?.(data)) return
        } catch (error) {
          if (!stop.signal.aborted) {
            const invalid = error instanceof ConsoleRequestError && [401, 403, 404].includes(error.status)
            setSnapshot((previous) => ({ path, data: !invalid && previous?.path === path ? previous.data : undefined, failed: true, error }))
          }
        }
      }
      if (!stop.signal.aborted) timer = window.setTimeout(() => { void refresh(false) }, period * (0.9 + Math.random() * 0.2))
    }
    void refresh(true)
    return () => {
      stop.abort()
      window.clearTimeout(timer)
    }
  }, [path, read, period, revision, complete])
  return snapshot?.path === path ? snapshot : undefined
}
