import { translate } from '@/shared/i18n/runtime'
import { request } from '@/features/session/client'

export function assetCSVQuery(filters: string): string {
  const values = new URLSearchParams(filters)
  if (values.get('kind') === 'bare-metal') {
    values.set('include_storage', 'true')
    values.set('include_processors', 'true')
    values.set('include_memory', 'true')
    values.set('include_network', 'true')
    values.set('include_firmware', 'true')
    values.set('include_chassis_health', 'true')
    values.set('include_chassis_temperature', 'true')
  }
  const query = values.toString()
  return query ? '?' + query : ''
}

export async function saveLargeAssetCSV(path: string, file: FileSystemFileHandle, signal: AbortSignal,
  onProgress: (fraction: number) => void) {
  const response = await request(path, { csv: true, stream: true, signal })
  const size = response.headers.get('Content-Length')
  const encoding = response.headers.get('Content-Encoding')
  const expected = size !== null && /^[1-9][0-9]*$/.test(size) ? Number(size) : NaN
  const invalid = () => new Error(translate('ui.large_asset_csv_incomplete'))
  if (!response.body || !Number.isSafeInteger(expected) || (encoding !== null && encoding !== 'identity')) {
    await response.body?.cancel().catch(() => undefined)
    throw invalid()
  }
  let received = 0
  let percentage = 0
  const count = new TransformStream<Uint8Array, Uint8Array>({
    transform(chunk, controller) {
      received += chunk.byteLength
      if (received > expected) throw invalid()
      controller.enqueue(chunk)
      const next = Math.floor(received * 100 / expected)
      if (next > percentage) {
        percentage = next
        onProgress(next / 100)
      }
    },
    flush() {
      if (received !== expected) throw invalid()
    },
  })
  signal.throwIfAborted()
  let writable: FileSystemWritableFileStream
  try {
    writable = await file.createWritable()
  } catch (error) {
    await response.body.cancel().catch(() => undefined)
    throw error
  }
  onProgress(0)
  await response.body.pipeThrough(count).pipeTo(writable, { signal }).catch((error: unknown) => {
    if (error instanceof TypeError) throw invalid()
    throw error
  })
}
