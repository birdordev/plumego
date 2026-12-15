import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { encodeTransfer, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const table = 'receipts'
const retention = 24 * 60 * 60 * 1000
const maxReceipts = 20
const receipt = z.object({ id: z.uuid(), action: z.enum(['archive', 'extract']), expiresAt: z.number().int().positive() })
const receipts = z.array(receipt).max(maxReceipts)
export type ArchiveReceiptTicket = z.infer<typeof receipt>
type SealedReceipts = { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; data: ArrayBuffer }

async function withArchiveReceipts<T>(scope: string, signal: AbortSignal,
  task: (tickets: ArchiveReceiptTicket[], save: (next: ArchiveReceiptTicket[]) => Promise<void>) => Promise<T>,
) {
  const identity = await transferIdentity('archive-receipt', [scope])
  if (!identity) return
  const { id, key, exclusive } = identity
  return exclusive(signal, async () => {
    const request = indexedDB.open('plumego-workspace-archive-receipts', 1)
    request.onupgradeneeded = () => request.result.createObjectStore(table, { keyPath: 'id' }).createIndex('expires', 'expiresAt')
    const db = await storageResult(request)
    db.onversionchange = () => db.close()
    function context(iv: Uint8Array<ArrayBuffer>, expiresAt: number) {
      return { name: 'AES-GCM', iv, additionalData: encodeTransfer(JSON.stringify([id, expiresAt])) }
    }
    async function save(next: ArchiveReceiptTicket[]) {
      signal.throwIfAborted()
      if (next.length > maxReceipts) throw new Error(translate('workspace_files.archive_receipts_full'))
      const expiresAt = Math.max(0, ...next.map((item) => item.expiresAt))
      const iv = crypto.getRandomValues(new Uint8Array(12))
      const data = next.length ? await crypto.subtle.encrypt(context(iv, expiresAt), key, encodeTransfer(JSON.stringify(next))) : undefined
      signal.throwIfAborted()
      const tx = db.transaction(table, 'readwrite')
      const done = storageDone(tx)
      const store = tx.objectStore(table)
      if (data) store.put({ id, expiresAt, iv, data } satisfies SealedReceipts)
      else store.delete(id)
      await done
    }
    try {
      const tx = db.transaction(table, 'readwrite')
      const store = tx.objectStore(table)
      pruneTransferStorage(store)
      const [row] = await Promise.all([storageResult(store.get(id)) as Promise<SealedReceipts | undefined>, storageDone(tx)])
      const raw = row && row.expiresAt > Date.now()
        ? await crypto.subtle.decrypt(context(row.iv, row.expiresAt), key, row.data) : undefined
      const tickets = raw ? receipts.parse(JSON.parse(new TextDecoder().decode(raw))).filter((item) => item.expiresAt > Date.now()) : []
      signal.throwIfAborted()
      return await task(tickets, save)
    } finally {
      db.close()
    }
  })
}

export function listArchiveReceipts(scope: string, signal: AbortSignal) {
  return withArchiveReceipts(scope, signal, async (tickets) => tickets)
}

export async function rememberArchiveReceipt(scope: string, { id, action }: Pick<ArchiveReceiptTicket, 'id' | 'action'>, signal: AbortSignal) {
  await withArchiveReceipts(scope, signal, async (tickets, save) => {
    if (!tickets.some((ticket) => ticket.id === id)) {
      await save([...tickets, { id, action, expiresAt: Date.now() + retention }])
    }
  })
}

export async function forgetArchiveReceipt(scope: string, id: string, signal: AbortSignal) {
  await withArchiveReceipts(scope, signal, async (tickets, save) => {
    const remaining = tickets.filter((ticket) => ticket.id !== id)
    if (remaining.length !== tickets.length) await save(remaining)
  })
}
