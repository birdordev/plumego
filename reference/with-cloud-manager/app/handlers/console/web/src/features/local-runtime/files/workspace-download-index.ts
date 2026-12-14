import { z } from 'zod'
import { workspaceStreamDownloadLimit } from './api'
import { validWorkspaceTarget } from './workspace-path'
import { encodeTransfer } from './workspace-transfer-storage'

export const downloadIndexStore = 'transfers'
export const downloadIndexScope = 'scope'

const checkpointEntry = z.object({
  path: z.string().refine(validWorkspaceTarget),
  size: z.int().min(0).max(workspaceStreamDownloadLimit),
  offset: z.int().min(0).max(workspaceStreamDownloadLimit),
}).refine(({ offset, size }) => offset <= size)

export type WorkspaceDownloadEntry = z.infer<typeof checkpointEntry> & { expiresAt: number }

type IndexIdentity = { id: string; key: CryptoKey }
type IndexMetadata = { id: string; scope: string; expiresAt: number; iv: Uint8Array<ArrayBuffer> }
type IndexRow = IndexMetadata & { ciphertext: ArrayBuffer }

function authenticationData({ id, scope, expiresAt, iv }: IndexMetadata) {
  return { name: 'AES-GCM', iv, additionalData: encodeTransfer(JSON.stringify([id, scope, expiresAt])) }
}

export async function sealDownloadIndex(identity: IndexIdentity, id: string, entry: WorkspaceDownloadEntry): Promise<IndexRow> {
  const { expiresAt, ...payload } = entry
  const metadata = { id, scope: identity.id, expiresAt, iv: crypto.getRandomValues(new Uint8Array(12)) }
  const ciphertext = await crypto.subtle.encrypt(authenticationData(metadata), identity.key, encodeTransfer(JSON.stringify(payload)))
  return { ...metadata, ciphertext }
}

export async function decodeDownloadIndex(identity: IndexIdentity, value: unknown): Promise<WorkspaceDownloadEntry | undefined> {
  const row = value as IndexRow
  if (!row || row.scope !== identity.id || !Number.isFinite(row.expiresAt) || row.expiresAt <= Date.now()) return
  try {
    const plaintext = await crypto.subtle.decrypt(authenticationData(row), identity.key, row.ciphertext)
    const entry = checkpointEntry.parse(JSON.parse(new TextDecoder().decode(plaintext)))
    return { ...entry, expiresAt: row.expiresAt }
  } catch (error) {
    console.warn('Workspace download checkpoint index entry is invalid', error instanceof DOMException ? error.name : undefined)
    return undefined
  }
}
