import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { ConsoleRequestError } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { createWorkspaceKey, decodeBase64, decodeWorkspaceText, openWorkspaceResult, type WorkspaceReadIntent } from './workspace-crypto'
import { workspaceWriteActionList, workspaceWritePathPolicy } from './workspace-write-actions'
import { workspaceReadPaths } from './workspace-read-paths'

export const workspaceRangeSize = 128 * 1024
export const workspaceBufferedDownloadLimit = 64 * 1024 * 1024
export const workspaceUploadLimit = 256 * 1024 * 1024
export const workspaceStreamDownloadLimit = 256 * 1024 * 1024
export const workspaceTransferLimit = workspaceStreamDownloadLimit
export const workspaceArchiveInputLimit = workspaceTransferLimit
export const workspaceArchiveTreeLimit = 512 * 1024 * 1024

const digest = z.string().regex(/^[a-f0-9]{64}$/)
const source = z.object({ name: z.string().min(1).max(96), generation: digest, write_public_key: z.string().length(88).optional(),
  read_paths: workspaceReadPaths.optional(),
  write_actions: workspaceWriteActionList.optional(),
  write_paths: workspaceWritePathPolicy.optional(),
  archive_tar_gzip: z.boolean().optional(),
  archive: z.boolean().optional(), recycle: z.boolean().optional(), copy: z.boolean().optional(), move: z.boolean().optional(), upload: z.boolean().optional() })
const sources = z.object({ items: z.array(source).max(16) })
const safeName = z.string().min(1).max(128).refine((name) => !name.startsWith('.') && !/[/\\\r\n\u0000]/u.test(name))
const page = z.object({
  items: z.array(z.object({ name: safeName, directory: z.boolean(), bytes: z.number().int().nonnegative().optional() })).max(100),
  next: safeName.optional(),
})
const text = z.object({ path: z.string().max(512), body: z.string().max(175_000), sha256: digest })
const range = z.object({
  offset: z.number().int().nonnegative(),
  size: z.number().int().min(0).max(workspaceStreamDownloadLimit),
  revision: digest,
  body: z.string().max(4 * Math.ceil(workspaceRangeSize / 3)),
})
const message = z.object({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'unavailable']), expires_at: time,
  sealed: z.object({ public_key: z.string().length(88), nonce: z.string().length(16), data: z.string().min(24).max(349_528) }).optional(),
})

export type WorkspaceSource = z.infer<typeof source>
export type WorkspaceListing = { filter: string; descending: boolean }

export function listWorkspaces(target: string, signal: AbortSignal) {
  return request(target, { signal }, sources)
}

export async function listWorkspacePage(target: string, site: WorkspaceSource, path: string, after: string,
  listing: WorkspaceListing, signal: AbortSignal,
) {
  const { filter, descending } = listing
  const response = await readWorkspace(target, site, { action: 'list', path, after, filter: filter || undefined, descending: descending || undefined }, signal)
  return z.object({ page }).parse(response).page
}

export async function readWorkspaceText(target: string, site: WorkspaceSource, path: string, signal: AbortSignal) {
  const response = await readWorkspace(target, site, { action: 'read', path }, signal)
  const file = z.object({ text }).parse(response).text
  if (file.path !== path) throw new Error(translate('workspace_files.invalid_result'))
  return { text: decodeWorkspaceText(file.body), digest: file.sha256 }
}

export async function readWorkspaceDigest(target: string, site: WorkspaceSource, path: string, signal: AbortSignal) {
  return (await readWorkspaceDigestInfo(target, site, path, signal)).sha256
}

export async function readWorkspaceDigestInfo(target: string, site: WorkspaceSource, path: string, signal: AbortSignal) {
  const response = await readTemporaryWorkspace(target, site, { action: 'digest', path }, signal)
  return z.object({ sha256: digest, size: z.number().int().nonnegative().max(workspaceTransferLimit).optional() }).parse(response)
}

export async function readWorkspaceRange(target: string, site: WorkspaceSource, path: string, offset: number,
  revision: string | undefined, signal: AbortSignal,
) {
  const response = await readTemporaryWorkspace(target, site, { action: 'range', path, offset, revision }, signal)
  const part = z.object({ range }).parse(response).range
  const body = decodeBase64(part.body)
  if (part.offset !== offset || (revision && part.revision !== revision) ||
    body.byteLength !== Math.min(workspaceRangeSize, part.size - offset)) {
    throw new Error(translate('workspace_files.invalid_result'))
  }
  return { ...part, body }
}

type WorkspaceReadOptions = Omit<WorkspaceReadIntent, 'id' | 'workspace' | 'generation'>

async function readTemporaryWorkspace(target: string, site: WorkspaceSource, input: WorkspaceReadOptions, signal: AbortSignal) {
  if (!globalThis.crypto?.subtle) throw new Error(translate('workspace_files.secure_required'))
  const id = crypto.randomUUID()
  try {
    return await readWorkspace(target, site, input, signal, id)
  } finally {
    // Release cancelled or completed ranges, including a POST whose response was lost.
    await request(target + '/requests/' + id, { method: 'DELETE', signal: AbortSignal.timeout(3_000) }).catch((error: unknown) => {
      console.warn('Workspace read release failed', error instanceof ConsoleRequestError ? error.status : undefined)
    })
  }
}

async function readWorkspace(target: string, site: WorkspaceSource, input: WorkspaceReadOptions,
  signal: AbortSignal, id?: string,
) {
  if (!globalThis.crypto?.subtle) throw new Error(translate('workspace_files.secure_required'))
  const keys = await createWorkspaceKey()
  signal.throwIfAborted()
  const intent = { id: id ?? crypto.randomUUID(), workspace: site.name, generation: site.generation, ...input }
  const requests = target + '/requests'
  const options = { method: 'POST', body: JSON.stringify({ ...intent, public_key: keys.publicKey }), signal }
  let result = await request(requests, options, message).catch((error: unknown) => {
    if (signal.aborted || (error instanceof ConsoleRequestError && error.status < 500)) throw error
    return request(requests, options, message)
  })
  const deadline = Math.min(Date.now() + (input.action === 'digest' ? 60_000 : 40_000), Date.parse(result.expires_at))
  while (result.id === intent.id && (result.status === 'pending' || result.status === 'claimed') && Date.now() < deadline) {
    await waitForRead(signal)
    result = await request(requests + '/' + intent.id, { signal }, message)
  }
  if (result.id !== intent.id) throw new Error(translate('workspace_files.invalid_result'))
  if (result.status === 'unavailable') throw new Error(input.action === 'range'
    ? translate('workspace_files.download_unavailable') : translate('workspace_files.unavailable'))
  if (result.status !== 'ready' || !result.sealed) throw new Error(translate('workspace_files.expired'))
  try {
    return await openWorkspaceResult(keys.privateKey, intent, result.sealed)
  } catch {
    throw new Error(translate('workspace_files.invalid_result'))
  }
}

function waitForRead(signal: AbortSignal) {
  signal.throwIfAborted()
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve() }, 900)
    function abort() { clearTimeout(timer); reject(signal.reason) }
    signal.addEventListener('abort', abort, { once: true })
  })
}
