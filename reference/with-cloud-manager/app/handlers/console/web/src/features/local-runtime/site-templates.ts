export const tools = ['logs', 'terminal', 'files', 'files-write']
export const machines = ['machine-create', 'machine-lease', 'machine-start', 'machine-stop', 'machine-delete']
export const clusters = ['k3s-start', 'k3s-stop', 'k3s-delete']
export const templates = [...tools, ...machines, ...clusters, 'preview', 'share']

export function siteTemplate(action: string, name: string, target: string, commit: string, distro: string) {
  if (!templates.includes(action) || !/^[a-z][a-z0-9-]{0,39}$/u.test(name)) return
  const cluster = clusters.includes(action)
  const git = action === 'preview' || action === 'share'
  const tool = tools.includes(action)
  if (!cluster && !(tool ? /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/u : /^[a-z][a-z0-9-]{0,39}$/u).test(target)) return
  if (git && !/^[a-f0-9]{40}$/u.test(commit)) return
  return {
    name, action, version: 'v1', target: cluster ? 'kiri-k8s' : target,
    binary: '/usr/local/bin/kiri', docker: '/usr/local/bin/docker', home: '/home/operator',
    ...(tool || git ? { port: 18081 } : {}),
    ...(tool || git || action === 'machine-lease' ? { seconds: 300 } : {}),
    ...(tool || action === 'share' ? { password_file: '/home/operator/cm/' + name + '.key' } : {}),
    ...(tool ? { uid: 65532 } : {}),
    ...(action.startsWith('files') ? { directory: '/tmp' } : {}),
    ...(['machine-create', 'machine-lease'].includes(action) ? { distro } : {}),
    ...(git ? { git: '/usr/bin/git', repository: '/home/operator/src/' + target, commit, app_port: 8080 } : {}),
    ...(action === 'share' ? { link_file: '/home/operator/cm/' + name + '.link' } : {}),
  }
}
