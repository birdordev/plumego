import { sessionSnapshot } from '@/features/session/store'
import { workspaceBufferedDownloadLimit, workspaceStreamDownloadLimit, workspaceRangeSize, type WorkspaceSource } from './api'
import { decodeDownloadIndex, downloadIndexScope, downloadIndexStore, sealDownloadIndex } from './workspace-download-index'
import { decodeBase64, workspaceSHA256 } from './workspace-crypto'
import { encodeTransfer as encode, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const databaseName = 'plumego-workspace-downloads'
const storeName = 'parts'
const tabSecretPrefix = 'plumego.workspace.downloads.v1:'
const retention = 60 * 60 * 1000
const maxParts = 2 * workspaceStreamDownloadLimit / workspaceRangeSize
const checkpointReadBatch = 16

export type DownloadCursor = { offset: number; size?: number; revision?: string; expiresAt: number }
export type DownloadCheckpoint = DownloadCursor & { parts: Uint8Array<ArrayBuffer>[] }
type PartInfo = { offset: number; size: number; revision: string }
type SealedPart = PartInfo & { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; ciphertext: ArrayBuffer }
type Identity = { id: string; key: CryptoKey }

export const emptyDownloadCursor = (): DownloadCursor => ({ offset: 0, expiresAt: Date.now() + retention })
export const emptyDownloadCheckpoint = (): DownloadCheckpoint => ({ ...emptyDownloadCursor(), parts: [] })

async function openDatabase() {
  const request = indexedDB.open(databaseName, 2)
  request.onupgradeneeded = (event) => {
    const db = request.result
    if (event.oldVersion === 0) {
      db.createObjectStore(storeName, { keyPath: ['id', 'offset'] }).createIndex('expires', 'expiresAt')
    }
    const index = db.createObjectStore(downloadIndexStore, { keyPath: 'id' })
    index.createIndex(downloadIndexScope, 'scope')
    index.createIndex('expires', 'expiresAt')
  }
  const db = await storageResult(request)
  db.onversionchange = () => db.close()
  return db
}

async function legacyIdentity(scope: string) {
  const profile = sessionSnapshot()?.profile
  if (!profile) return
  const session = await workspaceSHA256(encode(JSON.stringify([profile.tenant, profile.principal, profile.csrf])))
  let secret: string
  let seed: Uint8Array<ArrayBuffer>
  try {
    secret = sessionStorage.getItem(tabSecretPrefix + session) ?? ''
    if (secret.length !== 44) return
    seed = decodeBase64(secret)
  } catch {
    return
  }
  if (seed.byteLength !== 32) return
  const id = await workspaceSHA256(encode(JSON.stringify([secret, session, scope])))
  const input = await crypto.subtle.importKey('raw', seed, 'HKDF', false, ['deriveKey'])
  const key = await crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt: encode(session), info: encode(scope) },
    input, { name: 'AES-GCM', length: 256 }, false, ['decrypt'])
  return { id, key }
}

function partContext(part: Omit<SealedPart, 'ciphertext'>) {
  return { name: 'AES-GCM', iv: part.iv,
    additionalData: encode(JSON.stringify([part.id, part.offset, part.size, part.revision, part.expiresAt])) }
}

function consistentPart(row: SealedPart, state: DownloadCursor, id: string, limit: number) {
  return row.id === id && row.offset === state.offset && row.expiresAt > Date.now() &&
    Number.isInteger(row.size) && row.size >= row.offset && row.size <= limit &&
    /^[a-f0-9]{64}$/u.test(row.revision) &&
    (state.size === undefined || (row.size === state.size && row.revision === state.revision && row.expiresAt === state.expiresAt))
}

function partsRange(id: string) {
  return IDBKeyRange.bound([id, 0], [id, workspaceStreamDownloadLimit])
}

async function readParts(db: IDBDatabase, identity: Identity, limit: number,
  signal?: AbortSignal, consume?: (bytes: Uint8Array<ArrayBuffer>) => void | Promise<void>,
) {
  const state = emptyDownloadCursor()
  for (let lower = 0;;) {
    signal?.throwIfAborted()
    const transaction = lower === 0 ? db.transaction([storeName, downloadIndexStore], 'readwrite') : db.transaction(storeName)
    const store = transaction.objectStore(storeName)
    if (lower === 0) {
      pruneTransferStorage(store)
      pruneTransferStorage(transaction.objectStore(downloadIndexStore))
    }
    const range = IDBKeyRange.bound([identity.id, lower], [identity.id, workspaceStreamDownloadLimit])
    const [rows] = await Promise.all([
      storageResult(store.getAll(range, checkpointReadBatch)) as Promise<SealedPart[]>,
      storageDone(transaction),
    ])
    for (const row of rows) {
      signal?.throwIfAborted()
      if (!consistentPart(row, state, identity.id, limit) || state.offset === state.size) return
      const bytes = await crypto.subtle.decrypt(partContext(row), identity.key, row.ciphertext).catch(() => undefined)
      if (!bytes || bytes.byteLength !== Math.min(workspaceRangeSize, row.size - row.offset)) return
      signal?.throwIfAborted()
      await consume?.(new Uint8Array(bytes))
      state.size = row.size
      state.revision = row.revision
      state.expiresAt = row.expiresAt
      state.offset += bytes.byteLength
    }
    if (rows.length < checkpointReadBatch) return state
    lower = rows[rows.length - 1].offset + 1
  }
}

async function sealPart({ id, key }: Identity, part: PartInfo, bytes: Uint8Array<ArrayBuffer>, expiresAt: number) {
  const meta = { id, ...part, expiresAt, iv: crypto.getRandomValues(new Uint8Array(12)) }
  const ciphertext = await crypto.subtle.encrypt(partContext(meta), key, bytes)
  return { ...meta, ciphertext } satisfies SealedPart
}

async function migrateLegacy(db: IDBDatabase, identity: Identity, indexIdentity: Identity, legacy: Identity, path: string, signal: AbortSignal) {
  const existing = await storageResult(db.transaction(storeName).objectStore(storeName).getKey(partsRange(identity.id)))
  if (existing) return
  const parts: Uint8Array<ArrayBuffer>[] = []
  const state = await readParts(db, legacy, workspaceBufferedDownloadLimit, signal, (bytes) => { parts.push(bytes) })
  if (!state || state.size === undefined || state.revision === undefined) return
  const { size, revision, expiresAt } = state
  const rows = await Promise.all(parts.map((bytes, index) =>
    sealPart(identity, { offset: index * workspaceRangeSize, size, revision }, bytes, expiresAt)))
  const index = await sealDownloadIndex(indexIdentity, identity.id, { path, size, expiresAt, offset: state.offset })
  signal.throwIfAborted()
  const transaction = db.transaction([storeName, downloadIndexStore], 'readwrite')
  const done = storageDone(transaction)
  const store = transaction.objectStore(storeName)
  transaction.objectStore(downloadIndexStore).put(index)
  store.delete(partsRange(legacy.id))
  store.delete(partsRange(identity.id))
  rows.forEach((row) => store.put(row))
  await done
}

type WorkspaceDownloadScope = Pick<WorkspaceSource, 'name' | 'generation'>

function downloadIndexIdentity(target: string, site: WorkspaceDownloadScope) {
  return transferIdentity('download', [target, site.name, site.generation])
}

export async function listDownloadCheckpoints(target: string, site: WorkspaceDownloadScope, signal: AbortSignal) {
  const identity = await downloadIndexIdentity(target, site)
  signal.throwIfAborted()
  if (!identity) return []
  const db = await openDatabase()
  try {
    const transaction = db.transaction([storeName, downloadIndexStore], 'readwrite')
    const store = transaction.objectStore(downloadIndexStore)
    pruneTransferStorage(store)
    pruneTransferStorage(transaction.objectStore(storeName))
    const [rows] = await Promise.all([
      storageResult(store.index(downloadIndexScope).getAll(identity.id, maxParts)),
      storageDone(transaction),
    ])
    const entries = await Promise.all(rows.map((row: unknown) => decodeDownloadIndex(identity, row)))
    signal.throwIfAborted()
    return entries.flatMap((entry) => entry ? [entry] : []).sort((a, b) => b.expiresAt - a.expiresAt)
  } finally {
    db.close()
  }
}

export async function openDownloadCheckpoint(target: string, site: WorkspaceDownloadScope,
  path: string, signal: AbortSignal,
) {
  const scope = [target, site.name, site.generation, path]
  const [transfer, index] = await Promise.all([
    transferIdentity('download', scope), downloadIndexIdentity(target, site),
  ])
  signal.throwIfAborted()
  if (!transfer || !index) return
  const identity = transfer
  const indexIdentity = index
  const db = await openDatabase()
  const range = partsRange(identity.id)
  try {
    const legacy = await legacyIdentity(JSON.stringify(scope))
    if (legacy) await identity.exclusive(signal, () => migrateLegacy(db, identity, indexIdentity, legacy, path, signal))
  } catch (error) {
    db.close()
    throw error
  }

  async function clear() {
    const transaction = db.transaction([storeName, downloadIndexStore], 'readwrite')
    const done = storageDone(transaction)
    transaction.objectStore(storeName).delete(range)
    transaction.objectStore(downloadIndexStore).delete(identity.id)
    await done
  }

  // 打开面板时只读加密索引。取得独占锁后才可依据实际分段恢复传输。
  async function summary(signal: AbortSignal) {
    signal.throwIfAborted()
    const row = await storageResult(db.transaction(downloadIndexStore).objectStore(downloadIndexStore).get(identity.id))
    signal.throwIfAborted()
    const entry = await decodeDownloadIndex(indexIdentity, row)
    if (entry?.path === path) return entry
  }

  async function load(signal: AbortSignal) {
    const parts: Uint8Array<ArrayBuffer>[] = []
    const state = await readParts(db, identity, workspaceBufferedDownloadLimit, signal, (bytes) => { parts.push(bytes) })
    if (state) return { ...state, parts }
    return undefined
  }

  function scan(signal: AbortSignal, consume?: (bytes: Uint8Array<ArrayBuffer>) => Promise<void>) {
    return readParts(db, identity, workspaceStreamDownloadLimit, signal, consume)
  }

  async function append(part: PartInfo, bytes: Uint8Array<ArrayBuffer>, expiresAt: number) {
    if (expiresAt <= Date.now()) return false
    const row = await sealPart(identity, { offset: part.offset, size: part.size, revision: part.revision }, bytes, expiresAt)
    const index = await sealDownloadIndex(indexIdentity, identity.id, {
      path, size: part.size, offset: part.offset + bytes.byteLength, expiresAt,
    })
    const transaction = db.transaction([storeName, downloadIndexStore], 'readwrite')
    const done = storageDone(transaction)
    const store = transaction.objectStore(storeName)
    const count = store.count()
    let written = false
    count.onsuccess = () => {
      if (count.result >= maxParts) return
      store.put(row)
      transaction.objectStore(downloadIndexStore).put(index)
      written = true
    }
    await done
    return written
  }

  return { summary, load, scan, append, clear, exclusive: identity.exclusive, close: () => db.close() }
}

export type DownloadCheckpointStore = NonNullable<Awaited<ReturnType<typeof openDownloadCheckpoint>>>
