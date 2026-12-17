import { z } from 'zod'
import { sessionSnapshot } from '@/features/session/store'
import { workspaceUploadLimit, type WorkspaceSource } from './api'
import { workspaceSHA256 } from './workspace-crypto'
import { encodeTransfer as encode, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const prefix = 'plumego.workspace.upload.v1:'
const storeName = 'uploads'
const maxScopes = 32
const maxDraftsPerScope = 32
const digest = z.string().regex(/^[a-f0-9]{64}$/u)
export const uploadManifest = z.object({ id: z.uuid(), workspace: z.string(), generation: digest,
  path: z.string().min(1).max(512), sha256: digest, key_sha256: digest,
  size: z.number().int().min(0).max(workspaceUploadLimit) })
const timestamp = z.number().int().positive()
const checkpoint = z.object({ manifest: uploadManifest, expiresAt: timestamp, recoverUntil: timestamp.optional() })
const savedCheckpoints = z.union([z.array(checkpoint).min(1).max(maxDraftsPerScope), checkpoint])
export type UploadCheckpoint = z.infer<typeof checkpoint>
type SealedCheckpoint = { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; data: ArrayBuffer }

const retentionEnd = (value: UploadCheckpoint) => Math.max(value.expiresAt, value.recoverUntil ?? 0)

export function newUploadCheckpoint(manifest: UploadCheckpoint['manifest']): UploadCheckpoint {
  return { manifest, expiresAt: Date.now() + 60 * 60 * 1000 }
}

export function retainUploadReceipt(value: UploadCheckpoint): UploadCheckpoint {
  return { ...value, recoverUntil: Date.now() + 24 * 60 * 60 * 1000 }
}

async function legacyCheckpoint(scope: string[]) {
  const profile = sessionSnapshot()?.profile
  if (!profile) return
  const key = prefix + await workspaceSHA256(encode(JSON.stringify([profile.tenant, profile.principal, profile.csrf, ...scope])))
  const saved = sessionStorage.getItem(key)
  if (saved === null) return
  const value = checkpoint.parse(JSON.parse(saved))
  if (retentionEnd(value) > Date.now()) return { key, value }
  sessionStorage.removeItem(key)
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

  async function list(): Promise<UploadCheckpoint[]> {
    const transaction = db.transaction(storeName, 'readwrite')
    const store = transaction.objectStore(storeName)
    pruneTransferStorage(store)
    const [row] = await Promise.all([storageResult(store.get(id)) as Promise<SealedCheckpoint | undefined>, storageDone(transaction)])
    if (!row || row.expiresAt <= Date.now()) return []
    const decoded = await crypto.subtle.decrypt(sealContext(row.iv, row.expiresAt), key, row.data)
    const value = savedCheckpoints.parse(JSON.parse(new TextDecoder().decode(decoded)))
    const entries = Array.isArray(value) ? value : [value]
    if (row.id !== id || Math.max(...entries.map(retentionEnd)) !== row.expiresAt ||
      new Set(entries.map((entry) => entry.manifest.id)).size !== entries.length) {
      throw new Error('Invalid upload checkpoint cache')
    }
    return entries.filter((entry) => retentionEnd(entry) > Date.now())
  }

  async function load(draftID?: string) {
    const entries = await list()
    return draftID === undefined ? entries[0] : entries.find((entry) => entry.manifest.id === draftID)
  }

  // Call under the scope lock so concurrent tabs cannot replace each other's read/modify/write.
  async function save(entries: UploadCheckpoint[]) {
    if (entries.length === 0) {
      const transaction = db.transaction(storeName, 'readwrite')
      const done = storageDone(transaction)
      transaction.objectStore(storeName).delete(id)
      await done
      return true
    }
    const expiresAt = Math.max(...entries.map(retentionEnd))
    const iv = crypto.getRandomValues(new Uint8Array(12))
    const data = await crypto.subtle.encrypt(sealContext(iv, expiresAt), key, encode(JSON.stringify(entries)))
    const transaction = db.transaction(storeName, 'readwrite')
    const done = storageDone(transaction)
    const store = transaction.objectStore(storeName)
    pruneTransferStorage(store)
    // Existing scopes stay writable even when the browser cache is full.
    const current = store.getKey(id)
    const count = store.count()
    let written = false
    count.onsuccess = () => {
      if (current.result === undefined && count.result >= maxScopes) return
      store.put({ id, expiresAt, iv, data } satisfies SealedCheckpoint)
      written = true
    }
    await done
    return written
  }

  async function write(value: UploadCheckpoint) {
    const entries = await list()
    const remaining = entries.filter((entry) => entry.manifest.id !== value.manifest.id)
    if (retentionEnd(value) <= Date.now()) return save(remaining)
    if (remaining.length >= maxDraftsPerScope) return false
    return save([value, ...remaining])
  }

  // 在同一个工作区锁内一次保存全部新草稿，容量不足时不改动原记录。
  async function addBatch(values: UploadCheckpoint[]) {
    const entries = await list()
    const combined = [...values, ...entries]
    if (!values.length || combined.length > maxDraftsPerScope ||
      new Set(combined.map(({ manifest }) => manifest.id)).size !== combined.length) return false
    return save(combined)
  }

  async function remove(draftID: string) {
    const entries = await list()
    const remaining = entries.filter((entry) => entry.manifest.id !== draftID)
    if (remaining.length !== entries.length && !await save(remaining)) throw new Error('Could not update upload checkpoint cache')
  }

  try {
    const legacy = await legacyCheckpoint(scope)
    if (legacy) await exclusive(signal, async () => {
      const current = await load(legacy.value.manifest.id)
      if (current || await write(legacy.value)) {
        sessionStorage.removeItem(legacy.key)
      }
    })
  } catch (error) {
    db.close()
    throw error
  }
  return { list, load, write, addBatch, remove, exclusive, close: () => db.close() }
}

export type UploadCheckpointStore = NonNullable<Awaited<ReturnType<typeof openUploadCheckpoint>>>
