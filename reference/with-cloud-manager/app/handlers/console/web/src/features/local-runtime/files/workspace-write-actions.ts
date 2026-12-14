import { z } from 'zod'
import { validWorkspaceTarget } from './workspace-path'

export const workspaceWriteActions = ['edit', 'upload', 'copy', 'move', 'archive', 'extract', 'trash', 'restore'] as const
export const workspaceWriteActionList = z.array(z.enum(workspaceWriteActions)).max(workspaceWriteActions.length)
  .refine((actions) => new Set(actions).size === actions.length)

type Action = typeof workspaceWriteActions[number]
const prefixes = z.array(z.string().refine((prefix) => prefix === '.' || validWorkspaceTarget(prefix))).min(1).max(16)
export const workspaceWritePathPolicy = z.partialRecord(z.enum(workspaceWriteActions), z.strictObject({
  sources: prefixes.optional(),
  targets: prefixes,
}))
type WorkspacePathPolicy = z.infer<typeof workspaceWritePathPolicy>
type Capabilities = {
  write_actions?: readonly Action[]
  write_paths?: WorkspacePathPolicy
  write_public_key?: string
  upload?: boolean
  copy?: boolean
  move?: boolean
  archive?: boolean
  recycle?: boolean
}

export function allowsWorkspacePath(site: Capabilities, action: Action, path: string, role: 'sources' | 'targets' = 'targets'): boolean {
  if (!allowsWorkspaceWrite(site, action) || !validWorkspaceTarget(path)) return false
  if (!site.write_paths) return true
  return site.write_paths[action]?.[role]?.some((prefix) =>
    prefix === '.' || path === prefix || path.startsWith(prefix + '/')) ?? false
}

export function allowsWorkspaceWrite(site: Capabilities, action: Action): boolean {
  if (site.write_actions) return site.write_actions.includes(action)
  switch (action) {
    case 'edit': return Boolean(site.write_public_key)
    case 'upload': return Boolean(site.upload)
    case 'copy': return Boolean(site.copy)
    case 'move': return Boolean(site.move)
    case 'archive':
    case 'extract': return Boolean(site.archive)
    case 'trash':
    case 'restore': return Boolean(site.recycle)
  }
}
