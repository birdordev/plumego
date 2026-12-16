import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { encodeTransfer, pruneTransferStorage, storageDone, storageResult, transferIdentity } from './workspace-transfer-storage'

const table = 'receipts'
const retention = 24 * 60 * 60 * 1000
const maxReceipts = 20
const archiveReceipt = z.strictObject({ id: z.uuid(), action: z.enum(['archive', 'extract']), expiresAt: z.number().int().positive() })
const batchReceipt = z.strictObject({
  id: z.uuid(), kind: z.enum(['workspace-copy', 'workspace-move', 'workspace-recycle']),
  action: z.enum(['copy', 'move', 'trash', 'restore']), expiresAt: z.number().int().positive(),
  items: z.array(z.strictObject({ id: z.uuid(), binding: z.string().regex(/^[a-f0-9]{64}$/u) })).min(1).max(20),
}).refine(({ id, items, kind, action }) => items[0]?.id === id && new Set(items.map((item) => item.id)).size === items.length &&
  (kind === 'workspace-copy' ? action === 'copy' : kind === 'workspace-move' ? action === 'move' : action === 'trash' || action === 'restore'))
const receipts = z.array(z.union([archiveReceipt, batchReceipt])).max(maxReceipts)
export type ArchiveReceiptTicket = z.infer<typeof archiveReceipt>
export type BatchReceiptTicket = z.infer<typeof batchReceipt>
export type SubmissionReceiptTicket = ArchiveReceiptTicket | BatchReceiptTicket
export const workspaceReceiptsChanged = 'plumego:workspace-receipts-changed'
type SealedReceipts = { id: string; expiresAt: number; iv: Uint8Array<ArrayBuffer>; data: ArrayBuffer }

async function withSubmissionReceipts<T>(scope: string, signal: AbortSignal,
  task: (tickets: SubmissionReceiptTicket[], save: (next: SubmissionReceiptTicket[]) => Promise<void>) => Promise<T>,
) {
	// 沿用原归档回执的密钥命名空间，以便新版继续读取已保存的回执。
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
    async function save(next: SubmissionReceiptTicket[]) {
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
      document.dispatchEvent(new Event(workspaceReceiptsChanged))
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

export function listSubmissionReceipts(scope: string, signal: AbortSignal) {
  return withSubmissionReceipts(scope, signal, async (tickets) => tickets)
}

export async function rememberSubmissionReceipt(scope: string,
  input: Pick<ArchiveReceiptTicket, 'id' | 'action'> | Omit<BatchReceiptTicket, 'expiresAt'>, signal: AbortSignal,
) {
  await withSubmissionReceipts(scope, signal, async (tickets, save) => {
    const previous = tickets.find(({ id }) => id === input.id)
    const next = { ...input, expiresAt: previous?.expiresAt ?? Date.now() + retention }
    if (!previous) await save(receipts.parse([...tickets, next]))
    else if (JSON.stringify(previous) !== JSON.stringify(receipts.parse([next])[0])) {
      throw new Error(translate('workspace_files.invalid_result'))
    }
  })
}

export async function forgetSubmissionReceipt(scope: string, id: string, signal: AbortSignal) {
  await withSubmissionReceipts(scope, signal, async (tickets, save) => {
    const remaining = tickets.filter((ticket) => ticket.id !== id)
    if (remaining.length !== tickets.length) await save(remaining)
  })
}
