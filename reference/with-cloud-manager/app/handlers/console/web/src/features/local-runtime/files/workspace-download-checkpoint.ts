import { sessionSnapshot } from '@/features/session/store'
import { workspaceDownloadLimit, workspaceRangeSize, type WorkspaceSource } from './api'
import { decodeBase64, workspaceSHA256 } from './workspace-crypto'

const databaseName = 'plumego-workspace-downloads'
const storeName = 'parts'
const tabSecretPrefix = 'plumego.workspace.downloads.v1:'
const retention = 60 * 60 * 1000
const maxParts = 4 * workspaceDownloadLimit / workspaceRangeSize
const encode = (text: string) => new TextEncoder().encode(text)

export type DownloadCheckpoint = { offset: number; size?: number; revision?: string; expiresAt: number; parts: Uint8Array<ArrayBuffer>[] }
type PartInfo = { offset: number; size: number; revision: string }
type SealedPart = PartInfo & { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; ciphertext: ArrayBuffer }

export const emptyDownloadCheckpoint = (): DownloadCheckpoint => ({ offset: 0, expiresAt: Date.now() + retention, parts: [] })

function result<T>(request: IDBRequest<T>) {
  return new Promise<T>((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

function transactionDone(transaction: IDBTransaction) {
  return new Promise<void>((resolve, reject) => {
    transaction.oncomplete = () => resolve()
    transaction.onabort = () => reject(transaction.error)
  })
}

async function openDatabase() {
  const request = indexedDB.open(databaseName, 1)
  request.onupgradeneeded = () => {
    request.result.createObjectStore(storeName, { keyPath: ['id', 'offset'] }).createIndex('expires', 'expiresAt')
  }
  const db = await result(request)
  db.onversionchange = () => db.close()
  return db
}

async function secretForSession(session: string) {
  const key = tabSecretPrefix + session
  let secret = sessionStorage.getItem(key)
  for (let index = sessionStorage.length - 1; index >= 0; index--) {
    const name = sessionStorage.key(index)
    if (name?.startsWith(tabSecretPrefix) && name !== key) sessionStorage.removeItem(name)
  }
  if (!secret) {
    secret = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32))))
    sessionStorage.setItem(key, secret)
  }
  return decodeBase64(secret)
}

function pruneExpired(store: IDBObjectStore) {
  const expired = store.index('expires').openCursor(IDBKeyRange.upperBound(Date.now()))
  expired.onsuccess = () => {
    const cursor = expired.result
    if (!cursor) return
    cursor.delete()
    cursor.continue()
  }
}

function partContext(part: Omit<SealedPart, 'ciphertext'>) {
  return { name: 'AES-GCM', iv: part.iv,
    additionalData: encode(JSON.stringify([part.id, part.offset, part.size, part.revision, part.expiresAt])) }
}

function consistentPart(row: SealedPart, state: DownloadCheckpoint, id: string) {
  return row.id === id && row.offset === state.offset && row.expiresAt > Date.now() &&
    Number.isInteger(row.size) && row.size >= row.offset && row.size <= workspaceDownloadLimit &&
    /^[a-f0-9]{64}$/u.test(row.revision) &&
    (state.size === undefined || (row.size === state.size && row.revision === state.revision && row.expiresAt === state.expiresAt))
}

export async function openDownloadCheckpoint(target: string, site: WorkspaceSource, path: string) {
  const profile = sessionSnapshot()?.profile
  if (!profile || !globalThis.crypto?.subtle || !globalThis.indexedDB) return
  const session = await workspaceSHA256(encode(JSON.stringify([profile.tenant, profile.principal, profile.csrf])))
  const seed = await secretForSession(session)
  const scope = JSON.stringify([target, site.name, site.generation, path])
  const id = await workspaceSHA256(encode(JSON.stringify([btoa(String.fromCharCode(...seed)), session, scope])))
  const inputKey = await crypto.subtle.importKey('raw', seed, 'HKDF', false, ['deriveKey'])
  const key = await crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt: encode(session), info: encode(scope) },
    inputKey, { name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
  const db = await openDatabase()
  const range = IDBKeyRange.bound([id, 0], [id, workspaceDownloadLimit])

  async function clear() {
    const transaction = db.transaction(storeName, 'readwrite')
    const done = transactionDone(transaction)
    transaction.objectStore(storeName).delete(range)
    await done
  }

  async function load() {
    const transaction = db.transaction(storeName, 'readwrite')
    const complete = transactionDone(transaction)
    const store = transaction.objectStore(storeName)
    pruneExpired(store)
    const [rows] = await Promise.all([result(store.getAll(range, 1 + workspaceDownloadLimit / workspaceRangeSize)) as Promise<SealedPart[]>, complete])
    const state = emptyDownloadCheckpoint()
    try {
      for (const row of rows) {
        if (!consistentPart(row, state, id) || state.parts.length > 0 && state.offset === state.size) throw new Error()
        const bytes = new Uint8Array(await crypto.subtle.decrypt(partContext(row), key, row.ciphertext))
        if (bytes.byteLength !== Math.min(workspaceRangeSize, row.size - row.offset)) throw new Error()
        state.parts.push(bytes)
        state.size = row.size
        state.revision = row.revision
        state.expiresAt = row.expiresAt
        state.offset += bytes.byteLength
      }
      return state
    } catch {
      await clear()
      return emptyDownloadCheckpoint()
    }
  }

  async function append(part: PartInfo, bytes: Uint8Array<ArrayBuffer>, expiresAt: number) {
    if (expiresAt <= Date.now()) return
    const { offset, size, revision } = part
    const meta = { id, offset, size, revision, expiresAt, iv: crypto.getRandomValues(new Uint8Array(12)) }
    const ciphertext = await crypto.subtle.encrypt(partContext(meta), key, bytes)
    const transaction = db.transaction(storeName, 'readwrite')
    const done = transactionDone(transaction)
    const store = transaction.objectStore(storeName)
    const count = store.count()
    let written = false
    count.onsuccess = () => {
      if (count.result >= maxParts) return
      store.put({ ...meta, ciphertext } satisfies SealedPart)
      written = true
    }
    await done
    return written
  }

  return { load, append, clear, close: () => db.close() }
}

export type DownloadCheckpointStore = NonNullable<Awaited<ReturnType<typeof openDownloadCheckpoint>>>
