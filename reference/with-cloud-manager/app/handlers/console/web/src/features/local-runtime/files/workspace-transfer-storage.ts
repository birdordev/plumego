import { sessionSnapshot } from '@/features/session/store'
import { workspaceSHA256 } from './workspace-crypto'

export const encodeTransfer = (text: string) => new TextEncoder().encode(text)

export async function transferIdentity(kind: 'upload' | 'download' | 'download-batch' | 'archive-receipt', scope: readonly string[]) {
  const session = sessionSnapshot()
  if (!session || !globalThis.crypto?.subtle || !globalThis.indexedDB || !navigator.locks) return
  const { tenant, principal, csrf } = session.profile
  const namespace = JSON.stringify(['plumego.workspace.transfer.v2', kind, tenant, principal, session.project.id, ...scope])
  const id = await workspaceSHA256(encodeTransfer(JSON.stringify([namespace, csrf])))
  const input = await crypto.subtle.importKey('raw', encodeTransfer(csrf), 'HKDF', false, ['deriveKey'])
  const key = await crypto.subtle.deriveKey({
    name: 'HKDF', hash: 'SHA-256', salt: encodeTransfer('plumego.workspace.transfer.v2'), info: encodeTransfer(namespace),
  }, input, { name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
  function exclusive<T>(signal: AbortSignal, task: () => Promise<T>) {
    return navigator.locks.request('plumego.workspace.transfer.' + id, { signal }, () => {
      signal.throwIfAborted()
      if (sessionSnapshot() !== session) throw new DOMException('Session changed', 'AbortError')
      return task()
    })
  }
  return { id, key, exclusive }
}

export function storageResult<T>(request: IDBRequest<T>) {
  return new Promise<T>((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

export function storageDone(transaction: IDBTransaction) {
  return new Promise<void>((resolve, reject) => {
    transaction.oncomplete = () => resolve()
    transaction.onabort = () => reject(transaction.error)
  })
}

export function pruneTransferStorage(store: IDBObjectStore) {
  const expired = store.index('expires').openCursor(IDBKeyRange.upperBound(Date.now()))
  expired.onsuccess = () => {
    const cursor = expired.result
    if (!cursor) return
    cursor.delete()
    cursor.continue()
  }
}
