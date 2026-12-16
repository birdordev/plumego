import { request } from '@/features/session/client'
import type { z } from 'zod'

export async function readDatabaseCatalog<T extends { id: string; status: string }>(
  target: string, input: object, state: z.ZodType<T>, signal: AbortSignal,
): Promise<T> {
  const active = AbortSignal.any([signal, AbortSignal.timeout(30_000)])
  let result = await request(target, { method: 'POST', body: JSON.stringify(input), signal: active }, state)
  const readURL = target + '/' + encodeURIComponent(result.id)
  while (result.status === 'pending' || result.status === 'claimed') {
    await waitForCatalog(active)
    result = await request(readURL, { signal: active }, state)
  }
  return result
}

function waitForCatalog(signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    if (signal.aborted) {
      reject(signal.reason)
      return
    }
    const timer = window.setTimeout(() => {
      signal.removeEventListener('abort', cancel)
      resolve()
    }, 650)
    function cancel() {
      window.clearTimeout(timer)
      reject(signal.reason)
    }
    signal.addEventListener('abort', cancel, { once: true })
  })
}
