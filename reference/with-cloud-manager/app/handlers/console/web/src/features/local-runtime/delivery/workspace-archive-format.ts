export function workspaceArchiveFormat(path: string): 'ZIP' | 'TAR.GZ' | undefined {
  const name = path.toLowerCase()
  if (name.endsWith('.zip')) return 'ZIP'
  if (name.endsWith('.tar.gz') || name.endsWith('.tgz')) return 'TAR.GZ'
}

export function supportsWorkspaceArchive(path: string, tarGzip?: boolean) {
  const format = workspaceArchiveFormat(path)
  return format === 'ZIP' || format === 'TAR.GZ' && tarGzip === true
}
