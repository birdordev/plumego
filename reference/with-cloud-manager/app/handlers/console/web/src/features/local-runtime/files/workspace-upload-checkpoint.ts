import { z } from 'zod'
import { sessionSnapshot } from '@/features/session/store'
import { workspaceUploadLimit, type WorkspaceSource } from './api'
import { workspaceSHA256 } from './workspace-crypto'
import { encodeTransfer as encode, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const prefix = 'plumego.workspace.upload.v1:'
const storeName = 'uploads'
const maxDrafts = 32
const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const uploadManifest = z.object({ id: z.uuid(), workspace: z.string(), generation: digest,
  path: z.string().min(1).max(512), sha256: digest, key_sha256: digest,
  size: z.number().int().min(0).max(workspaceUploadLimit) })
const timestamp = z.number().int().positive()
const checkpoint = z.object({ manifest: uploadManifest, expiresAt: timestamp, recoverUntil: timestamp.optional() })
export type UploadCheckpoint = z.infer<typeof checkpoint>
type SealedCheckpoint = { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; data: ArrayBuffer }

const retentionEnd = (value: UploadCheckpoint) => Math.max(value.expiresAt, value.recoverUntil ?? 0)

export function retainUploadReceipt(value: UploadCheckpoint): UploadCheckpoint {
  return { ...value, recoverUntil: Date.now() + 24 * 60 * 60 * 1000 }
}

async function legacyCheckpoint(scope: string[]) {
  const profile = sessionSnapshot()?.profile
  if (!profile) return
  const key = prefix + await workspaceSHA256(encode(JSON.stringify([profile.tenant, profile.principal, profile.csrf, ...scope])))
  try {
    const value = checkpoint.parse(JSON.parse(sessionStorage.getItem(key) ?? 'null'))
    if (value.expiresAt > Date.now()) return { key, value }
    sessionStorage.removeItem(key)
  } catch {
    return
  }
}

async function openDatabase() {
  const request = indexedDB.open('plumego-workspace-uploads', 1)
  request.onupgradeneeded = () => {
    request.result.createObjectStore(storeName, { keyPath: 'id' }).createIndex('expires', 'expiresAt')
  }
  const db = await storageResult(request)
  db.onversionchange = () => db.close()
  return db
}

export async function openUploadCheckpoint(target: string,
  site: Pick<WorkspaceSource, 'name' | 'generation' | 'write_public_key'>, signal: AbortSignal, directoryScope?: string,
) {
  const scope = [target, site.name, site.generation, site.write_public_key ?? '']
  if (directoryScope !== undefined) scope.push(directoryScope)
  const identity = await transferIdentity('upload', scope)
  if (!identity) return
  const { id, key, exclusive } = identity
  const db = await openDatabase()
  function sealContext(iv: Uint8Array<ArrayBuffer>, expiresAt: number) {
    return { name: 'AES-GCM', iv, additionalData: encode(JSON.stringify([id, expiresAt])) }
  }

  async function load(): Promise<UploadCheckpoint | undefined> {
    const transaction = db.transaction(storeName, 'readwrite')
    const store = transaction.objectStore(storeName)
    pruneTransferStorage(store)
    const [row] = await Promise.all([storageResult(store.get(id)) as Promise<SealedCheckpoint | undefined>, storageDone(transaction)])
    if (!row || row.id !== id || row.expiresAt <= Date.now()) return
    try {
      const decoded = await crypto.subtle.decrypt(sealContext(row.iv, row.expiresAt), key, row.data)
      const value = checkpoint.parse(JSON.parse(new TextDecoder().decode(decoded)))
      if (retentionEnd(value) === row.expiresAt) return value
    } catch {
      return
    }
  }

  async function write(value?: UploadCheckpoint) {
    if (!value || retentionEnd(value) <= Date.now()) {
      const transaction = db.transaction(storeName, 'readwrite')
      const done = storageDone(transaction)
      transaction.objectStore(storeName).delete(id)
      await done
      return true
    }
    const expiresAt = retentionEnd(value)
    const iv = crypto.getRandomValues(new Uint8Array(12))
    const data = await crypto.subtle.encrypt(sealContext(iv, expiresAt), key, encode(JSON.stringify(value)))
    const transaction = db.transaction(storeName, 'readwrite')
    const done = storageDone(transaction)
    const store = transaction.objectStore(storeName)
    pruneTransferStorage(store)
    // An existing draft stays writable even when the cache is full.
    const current = store.getKey(id)
    const count = store.count()
    let written = false
    count.onsuccess = () => {
      if (current.result === undefined && count.result >= maxDrafts) return
      store.put({ id, expiresAt, iv, data } satisfies SealedCheckpoint)
      written = true
    }
    await done
    return written
  }

  try {
    const legacy = await legacyCheckpoint(scope)
    if (legacy) await exclusive(signal, async () => {
      const current = await load()
      if (current || await write(legacy.value)) {
        try { sessionStorage.removeItem(legacy.key) } catch { /* already migrated */ }
      }
    })
  } catch (error) {
    db.close()
    throw error
  }
  return { load, write, exclusive, close: () => db.close() }
}

export type UploadCheckpointStore = NonNullable<Awaited<ReturnType<typeof openUploadCheckpoint>>>
