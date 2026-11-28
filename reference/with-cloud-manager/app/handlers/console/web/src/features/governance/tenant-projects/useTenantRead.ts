import { useEffect } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'

export function useTenantRead<Data>(target: string, read: (target: string, signal: AbortSignal) => Promise<Data>, expireSession: () => void) {
  const result = useResourceRead(target, read)
  useEffect(() => {
    if (result.state === 'error' && result.error instanceof ConsoleRequestError && result.error.status === 401) expireSession()
  }, [result, expireSession])
  return result
}
