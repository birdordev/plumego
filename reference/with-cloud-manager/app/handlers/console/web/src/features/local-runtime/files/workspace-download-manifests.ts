import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { validateDownloadSelection, workspaceFileBatchLimit, type DownloadItem } from './workspace-download-batch'
import { allowsWorkspaceRead } from './workspace-read-paths'
import { encodeTransfer, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const table = 'batches'
const maxManifests = 64
const selection = z.array(z.strictObject({ path: z.string(), size: z.int() })).min(1).max(workspaceFileBatchLimit)
type Identity = NonNullable<Awaited<ReturnType<typeof transferIdentity>>>
type Row = { scope: string; id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; payload: ArrayBuffer }
export type DownloadManifest = Pick<Row, 'id' | 'expiresAt'> & { items: DownloadItem[] }

function context(row: Omit<Row, 'payload'>) {
  return { name: 'AES-GCM', iv: row.iv, additionalData: encodeTransfer(JSON.stringify([row.scope, row.id, row.expiresAt])) }
}

export async function sealManifest(scope: string, key: CryptoKey, entry: DownloadManifest): Promise<Row> {
  const row = { scope, id: entry.id, expiresAt: entry.expiresAt, iv: crypto.getRandomValues(new Uint8Array(12)) }
  const payload = await crypto.subtle.encrypt(context(row), key, encodeTransfer(JSON.stringify(entry.items)))
  return { ...row, payload }
}

export async function readManifest(scope: string, key: CryptoKey, site: WorkspaceSource, row: Row): Promise<DownloadManifest | undefined> {
  if (row.scope !== scope || row.expiresAt <= Date.now()) return
  const raw = await crypto.subtle.decrypt(context(row), key, row.payload)
  const items = selection.parse(JSON.parse(new TextDecoder().decode(raw)))
  if (!items.every(({ path }) => allowsWorkspaceRead(site, path))) return
  validateDownloadSelection(site, items)
  return { id: row.id, expiresAt: row.expiresAt, items }
}

async function database() {
  const request = indexedDB.open('plumego-workspace-download-batches', 1)
  request.onupgradeneeded = () => {
    const store = request.result.createObjectStore(table, { keyPath: ['scope', 'id'] })
    store.createIndex('scope', 'scope')
    store.createIndex('expires', 'expiresAt')
  }
  const db = await storageResult(request)
  db.onversionchange = () => db.close()
  return db
}

async function identity(target: string, site: WorkspaceSource) {
  return transferIdentity('download-batch', [target, site.name, site.generation])
}

export async function listDownloadManifests(target: string, site: WorkspaceSource, signal: AbortSignal) {
  const owner = await identity(target, site)
  if (!owner) return { entries: [], damaged: false }
  signal.throwIfAborted()
  const db = await database()
  try {
    const tx = db.transaction(table, 'readwrite')
    const store = tx.objectStore(table)
    pruneTransferStorage(store)
    const [rows] = await Promise.all([storageResult(store.index('scope').getAll(owner.id, maxManifests)) as Promise<Row[]>, storageDone(tx)])
    const entries: DownloadManifest[] = []
    let damaged = false
    for (const row of rows) {
      signal.throwIfAborted()
      try {
        const entry = await readManifest(owner.id, owner.key, site, row)
        if (entry) entries.push(entry)
      } catch (error) {
        if (signal.aborted) throw error
        damaged = true
      }
    }
    return { entries: entries.sort((a, b) => b.expiresAt - a.expiresAt), damaged }
  } finally {
    db.close()
  }
}

async function insert(db: IDBDatabase, owner: Identity, entry: DownloadManifest) {
  const row = await sealManifest(owner.id, owner.key, entry)
  const tx = db.transaction(table, 'readwrite')
  const done = storageDone(tx)
  const store = tx.objectStore(table)
  pruneTransferStorage(store)
  const count = store.count()
  let saved = false
  count.onsuccess = () => {
    if (count.result >= maxManifests) return
    store.add(row)
    saved = true
  }
  await done
  return saved
}

function remove(db: IDBDatabase, scope: string, id: string) {
  const tx = db.transaction(table, 'readwrite')
  const done = storageDone(tx)
  tx.objectStore(table).delete([scope, id])
  return done
}

function unavailable() {
  return new Error(translate('workspace_files.zip_expired'))
}

// 先锁定批次，再由下载器按路径顺序锁定文件。等待期间已完成或被移除的批次不得重新执行。
export async function withDownloadManifest(target: string, site: WorkspaceSource, items: DownloadItem[], signal: AbortSignal,
  action: { id: string; discard: true } | {
    id?: string; discard?: false; saved: (id: string) => void; warning: () => void; transfer: () => Promise<void>
  },
) {
  const savedID = action.id
  validateDownloadSelection(site, items)
  const owner = await identity(target, site)
  signal.throwIfAborted()
  if (!owner) {
    if (savedID || action.discard) throw unavailable()
    action.warning()
    return action.transfer()
  }
  const id = savedID ?? crypto.randomUUID()
  await navigator.locks.request('plumego.zip.' + owner.id + '.' + id, { signal }, async () => {
    signal.throwIfAborted()
    if ((await identity(target, site))?.id !== owner.id) throw unavailable()
    let db: IDBDatabase
    try {
      db = await database()
    } catch (error) {
      if (savedID || action.discard) throw error
      console.warn('workspace.download.manifest.unavailable', error instanceof DOMException ? error.name : undefined)
      action.warning()
      return action.transfer()
    }
    try {
      let stored = true
      if (savedID) {
        const tx = db.transaction(table)
        const [row] = await Promise.all([storageResult(tx.objectStore(table).get([owner.id, id])) as Promise<Row | undefined>, storageDone(tx)])
        const current = row && await readManifest(owner.id, owner.key, site, row)
        if (!current || current.items.length !== items.length ||
          current.items.some((item, i) => item.path !== items[i].path || item.size !== items[i].size)) throw unavailable()
      } else if (!action.discard) {
        try {
          stored = await insert(db, owner, { id, items, expiresAt: Date.now() + 3_600_000 })
        } catch (error) {
          console.warn('workspace.download.manifest.write_failed', error instanceof DOMException ? error.name : undefined)
          stored = false
        }
        if (stored) action.saved(id)
        else action.warning()
      }
      signal.throwIfAborted()
      if (!action.discard) await action.transfer()
      if (stored) {
        try {
          await remove(db, owner.id, id)
        } catch (error) {
          if (action.discard) throw error
          console.warn('workspace.download.manifest.clear_failed', error instanceof DOMException ? error.name : undefined)
          action.warning()
        }
      }
    } finally {
      db.close()
    }
  })
}
