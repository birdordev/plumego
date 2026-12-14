import { z } from 'zod'
import { validWorkspaceTarget } from './workspace-path'

export const workspaceReadPaths = z.array(z.string().refine((path) => path === '.' || validWorkspaceTarget(path))).max(16)
  .refine((paths) => new Set(paths).size === paths.length)

export function allowsWorkspaceRead(site: { read_paths?: readonly string[] }, path: string): boolean {
  return !site.read_paths || site.read_paths.some((prefix) =>
    prefix === '.' || path === prefix || path.startsWith(prefix + '/'))
}
