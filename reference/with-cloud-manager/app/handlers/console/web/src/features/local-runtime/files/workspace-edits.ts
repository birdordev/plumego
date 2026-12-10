import { z } from 'zod'
import { request } from '@/features/session/client'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { decodeBase64, sealWorkspaceBody } from './workspace-crypto'

const workspaceRoute = /^\/v1\/tenants\/([^/]+)\/projects\/([^/]+)\/local-connectors\/([^/]+)\/file-workspaces$/u
const operation = z.object({ id: z.uuid() })
export const workspaceEditMaxBytes = 128 * 1024

async function sha256(bytes: Uint8Array<ArrayBuffer>) {
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
  return Array.from(digest, (byte) => byte.toString(16).padStart(2, '0')).join('')
}

export async function prepareWorkspaceEdit(target: string, site: WorkspaceSource, path: string, baseline: string, text: string) {
  const route = workspaceRoute.exec(target)
  if (!globalThis.crypto?.subtle || !route || !site.write_public_key) {
    throw new Error(translate('workspace_files.edit_unavailable'))
  }
  const encoder = new TextEncoder()
  const body = encoder.encode(text)
  if (body.byteLength > workspaceEditMaxBytes || text.includes('\x00')) throw new Error(translate('workspace_files.edit_invalid'))
  const replacement = await sha256(body)
  if (replacement === baseline) throw new Error(translate('workspace_files.edit_unchanged'))

  const id = crypto.randomUUID()
  const recipient = decodeBase64(site.write_public_key)
  const keyHash = await sha256(recipient)
  const scope = route.slice(1).map(decodeURIComponent)
  const info = encoder.encode(['plumego.workspace.edit.v1', ...scope, id, site.name, site.generation, path, baseline, replacement, keyHash].join('\x00'))
  const sealed = await sealWorkspaceBody(recipient, info, body)
  return { id, workspace: site.name, generation: site.generation, path, baseline_sha256: baseline,
    replacement_sha256: replacement, key_sha256: keyHash, sealed }
}

export async function submitWorkspaceEdit(target: string, input: Awaited<ReturnType<typeof prepareWorkspaceEdit>>) {
  const result = await request(target + '/edits', { method: 'POST', body: JSON.stringify(input) }, operation)
  if (result.id !== input.id) throw new Error(translate('workspace_files.invalid_result'))
  return result.id
}
