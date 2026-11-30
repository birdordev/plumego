import { operationFrames } from './stream-frames'
import { eventCursorFingerprint, type OperationEvent } from './schema'

const defaultRetry = 2000
const maxRetry = 60_000
const attemptTimeout = 12_000
const retriableStatuses = new Set([408, 429, 502, 503, 504])
const eventSequence = /^(0|[1-9][0-9]{0,18})$/
const maxSequence = 9223372036854775807n

type StreamState = 'connected' | 'retrying'
type StreamResult = 'stopped' | 'finished' | 'access-revoked' | 'unavailable' | 'invalid' | 'cursor-ahead' | 'cursor-diverged'

type StreamOptions = {
  target: string
  after: string
  fingerprint?: string
  signal: AbortSignal
  onState: (state: StreamState) => void
  onEvent: (event: OperationEvent) => void
}

export async function followOperationEvents({ target, after, fingerprint, signal, onState, onEvent }: StreamOptions): Promise<StreamResult> {
  const url = new URL(target + '/events/stream', location.origin)
  if (!target.startsWith('/') || url.origin !== location.origin || !eventSequence.test(after)) return 'invalid'
  url.search = new URLSearchParams({ after }).toString()
  const initial = BigInt(after)
  if (initial > maxSequence || (fingerprint !== undefined && (initial === 0n || !eventCursorFingerprint.test(fingerprint)))) return 'invalid'
  let cursor = initial
  while (!signal.aborted) {
    const headers = new Headers({ Accept: 'text/event-stream', Prefer: 'operation-terminal-status' })
    if (cursor !== initial) headers.set('Last-Event-ID', cursor.toString())
    if (fingerprint) headers.set('Operation-Event-Cursor-Fingerprint', fingerprint)
    const response = await fetch(url, { headers, signal: AbortSignal.any([signal, AbortSignal.timeout(attemptTimeout)]),
      credentials: 'same-origin', redirect: 'error', cache: 'no-store' }).catch(() => undefined)
    let delay = defaultRetry
    if (fingerprint && (response?.status === 200 || response?.status === 204) &&
        response.headers.get('Operation-Event-Cursor-Verified') !== 'true') {
      await response.body?.cancel().catch(() => undefined)
      return 'invalid'
    }
    if (response?.status === 204) {
      const status = response.headers.get('Operation-Status')
      return cursor > 0n && (status === 'succeeded' || status === 'failed') ? 'finished' : 'invalid'
    }
    if (response?.status === 200) {
      const media = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
      if (media !== 'text/event-stream' || !response.body) {
        await response.body?.cancel().catch(() => undefined)
        return 'invalid'
      }
      onState('connected')
      try {
        for await (const frame of operationFrames(response.body)) {
          if (signal.aborted) return 'stopped'
          if (frame.kind === 'access-revoked') return frame.kind
          const sequence = BigInt(frame.event.sequence)
          if (fingerprint && (frame.event.cursor_fingerprint === undefined ||
              (sequence === cursor && frame.event.cursor_fingerprint !== fingerprint))) return 'invalid'
          if (sequence <= cursor) continue
          onEvent(frame.event)
          cursor = sequence
          fingerprint = frame.event.cursor_fingerprint
          if (frame.event.status === 'succeeded' || frame.event.status === 'failed') return 'finished'
        }
      } catch {
        return 'invalid'
      }
    } else if (response) {
      await response.body?.cancel().catch(() => undefined)
      if (response.status === 401 || response.status === 403) return 'access-revoked'
      if (response.status === 409) {
        const latest = response.headers.get('Operation-Event-Last-Sequence')
        if (latest !== null) {
          if (!eventSequence.test(latest) || BigInt(latest) > maxSequence) return 'invalid'
          const conflict = response.headers.get('Operation-Event-Cursor-Conflict')
          if (conflict === 'diverged' && fingerprint && BigInt(latest) >= cursor) return 'cursor-diverged'
          return conflict === null && BigInt(latest) < cursor ? 'cursor-ahead' : 'invalid'
        }
      }
      if (!retriableStatuses.has(response.status)) return 'unavailable'
      delay = retryDelay(response.headers.get('Retry-After'))
    }
    if (!signal.aborted) {
      onState('retrying')
      await waitForRetry(delay, signal)
    }
  }
  return 'stopped'
}

function retryDelay(value: string | null): number {
  if (!value) return defaultRetry
  const requested = /^\d+$/.test(value) ? Number(value) * 1000 : Date.parse(value) - Date.now()
  return Number.isNaN(requested) ? defaultRetry : Math.min(maxRetry, Math.max(defaultRetry, requested))
}

function waitForRetry(delay: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.resolve()
  return new Promise((resolve) => {
    const timer = setTimeout(finish, delay)
    signal.addEventListener('abort', finish, { once: true })
    function finish() {
      clearTimeout(timer)
      signal.removeEventListener('abort', finish)
      resolve()
    }
  })
}
