import { sessionSnapshot } from '@/features/session/store'
import { workspaceTransferLimit, workspaceRangeSize, type WorkspaceSource } from './api'
import { decodeBase64, workspaceSHA256 } from './workspace-crypto'
import { encodeTransfer as encode, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const databaseName = 'plumego-workspace-downloads'
const storeName = 'parts'
const tabSecretPrefix = 'plumego.workspace.downloads.v1:'
const retention = 60 * 60 * 1000
const maxParts = 128 * 1024 * 1024 / workspaceRangeSize
const checkpointReadBatch = 16

export type DownloadCheckpoint = { offset: number; size?: number; revision?: string; expiresAt: number; parts: Uint8Array<ArrayBuffer>[] }
type PartInfo = { offset: number; size: number; revision: string }
type SealedPart = PartInfo & { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; ciphertext: ArrayBuffer }
type Identity = { id: string; key: CryptoKey }

export const emptyDownloadCheckpoint = (): DownloadCheckpoint => ({ offset: 0, expiresAt: Date.now() + retention, parts: [] })

async function openDatabase() {
  const request = indexedDB.open(databaseName, 1)
  request.onupgradeneeded = () => {
    request.result.createObjectStore(storeName, { keyPath: ['id', 'offset'] }).createIndex('expires', 'expiresAt')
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

function consistentPart(row: SealedPart, state: DownloadCheckpoint, id: string) {
  return row.id === id && row.offset === state.offset && row.expiresAt > Date.now() &&
    Number.isInteger(row.size) && row.size >= row.offset && row.size <= workspaceTransferLimit &&
    /^[a-f0-9]{64}$/u.test(row.revision) &&
    (state.size === undefined || (row.size === state.size && row.revision === state.revision && row.expiresAt === state.expiresAt))
}

function partsRange(id: string) {
  return IDBKeyRange.bound([id, 0], [id, workspaceTransferLimit])
}

async function readParts(db: IDBDatabase, identity: Identity) {
  const state = emptyDownloadCheckpoint()
  for (let lower = 0;;) {
    const transaction = db.transaction(storeName, lower === 0 ? 'readwrite' : 'readonly')
    const store = transaction.objectStore(storeName)
    if (lower === 0) pruneTransferStorage(store)
    const range = IDBKeyRange.bound([identity.id, lower], [identity.id, workspaceTransferLimit])
    const [rows] = await Promise.all([
      storageResult(store.getAll(range, checkpointReadBatch)) as Promise<SealedPart[]>,
      storageDone(transaction),
    ])
    for (const row of rows) {
      if (!consistentPart(row, state, identity.id) || state.parts.length > 0 && state.offset === state.size) return
      const bytes = await crypto.subtle.decrypt(partContext(row), identity.key, row.ciphertext).catch(() => undefined)
      if (!bytes || bytes.byteLength !== Math.min(workspaceRangeSize, row.size - row.offset)) return
      state.parts.push(new Uint8Array(bytes))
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

async function migrateLegacy(db: IDBDatabase, identity: Identity, legacy: Identity) {
  if ((await readParts(db, identity))?.size !== undefined) return
  const state = await readParts(db, legacy)
  if (!state || state.size === undefined || state.revision === undefined) return
  const { size, revision, expiresAt } = state
  const rows = await Promise.all(state.parts.map((bytes, index) =>
    sealPart(identity, { offset: index * workspaceRangeSize, size, revision }, bytes, expiresAt)))
  const transaction = db.transaction(storeName, 'readwrite')
  const done = storageDone(transaction)
  const store = transaction.objectStore(storeName)
  store.delete(partsRange(legacy.id))
  store.delete(partsRange(identity.id))
  rows.forEach((row) => store.put(row))
  await done
}

export async function openDownloadCheckpoint(target: string, site: WorkspaceSource, path: string, signal: AbortSignal) {
  const scope = [target, site.name, site.generation, path]
  const transfer = await transferIdentity('download', scope)
  if (!transfer) return
  const identity = transfer
  const db = await openDatabase()
  const range = partsRange(identity.id)
  try {
    const legacy = await legacyIdentity(JSON.stringify(scope))
    if (legacy) await identity.exclusive(signal, () => migrateLegacy(db, identity, legacy))
  } catch (error) {
    db.close()
    throw error
  }

  async function clear() {
    const transaction = db.transaction(storeName, 'readwrite')
    const done = storageDone(transaction)
    transaction.objectStore(storeName).delete(range)
    await done
  }

  async function load(repair = false) {
    const state = await readParts(db, identity)
    if (state) return state
    if (repair) await clear()
    return emptyDownloadCheckpoint()
  }

  async function append(part: PartInfo, bytes: Uint8Array<ArrayBuffer>, expiresAt: number) {
    if (expiresAt <= Date.now()) return false
    const row = await sealPart(identity, { offset: part.offset, size: part.size, revision: part.revision }, bytes, expiresAt)
    const transaction = db.transaction(storeName, 'readwrite')
    const done = storageDone(transaction)
    const store = transaction.objectStore(storeName)
    const count = store.count()
    let written = false
    count.onsuccess = () => {
      if (count.result >= maxParts) return
      store.put(row)
      written = true
    }
    await done
    return written
  }

  return { load, append, clear, exclusive: identity.exclusive, close: () => db.close() }
}

export type DownloadCheckpointStore = NonNullable<Awaited<ReturnType<typeof openDownloadCheckpoint>>>
