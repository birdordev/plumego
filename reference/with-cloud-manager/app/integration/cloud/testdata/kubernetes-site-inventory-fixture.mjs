import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, realpathSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { isIPv4 } from 'node:net'
import { basename, dirname, join, resolve } from 'node:path'
import { parseArgs } from 'node:util'

const namespace = 'cmp-k3s-acceptance'
const anchor = namespace + '-anchor'
const site = 'dev-local'
const revision = 2
const readers = {
  node_reader: 'node-reader',
  storage_reader: 'storage-reader',
  service_reader: 'service-reader',
  ingress_reader: 'ingress-reader',
  namespace_policy_reader: 'namespace-policy-reader',
  workload_policy_reader: 'workload-policy-reader',
}

function query(kubeconfig, cache, ...args) {
  try {
    return execFileSync('kubectl', ['--kubeconfig', kubeconfig, '--cache-dir', cache, ...args], {
      encoding: 'utf8', timeout: 30_000, stdio: ['ignore', 'pipe', 'pipe'],
    }).trim()
  } catch {
    throw new Error('kubectl ' + args[0] + ' 执行失败，请核对专用集群及验收角色')
  }
}

function prepareCluster(kubectl) {
  const prefix = ['config', 'view', '--minify', '--flatten', '--raw']
  const server = kubectl(...prefix, '-o', 'jsonpath={.clusters[0].cluster.server}')
  const host = /^https:\/\/(\[[0-9a-f:]+\]|[0-9.]+)(?::[0-9]+)?\/?$/i.exec(server)?.[1]
  const endpoint = host && URL.canParse(server) && new URL(server)
  if (!endpoint || !(endpoint.hostname === '[::1]' || (isIPv4(host) && host.startsWith('127.')))) {
    throw new Error('验收 kubeconfig 必须指向专用的回环 HTTPS 端点')
  }
  const rawCA = kubectl(...prefix, '-o', 'jsonpath={.clusters[0].cluster.certificate-authority-data}')
  const decoded = Buffer.from(rawCA, 'base64')
  const ca = decoded.toString('utf8')
  if (decoded.toString('base64') !== rawCA || !ca.includes('-----BEGIN CERTIFICATE-----') || /[^\x00-\x7f]/.test(ca)) {
    throw new Error('专用集群的 kubeconfig 缺少有效 CA')
  }
  let version
  try {
    version = JSON.parse(kubectl('get', '--raw', '/version')).gitVersion
  } catch {
    throw new Error('无法读取专用集群的版本')
  }
  const uid = kubectl('get', 'namespace', anchor, '-o', 'jsonpath={.metadata.uid}')
  if (!uid || typeof version !== 'string' || !version) throw new Error('专用集群缺少验收锚点 UID 或集群版本')
  return { server, ca, version, uid }
}

function issueReader(kubectl, name) {
  const uid = kubectl('--namespace', namespace, 'get', 'serviceaccount', name, '-o', 'jsonpath={.metadata.uid}')
  const token = kubectl('--namespace', namespace, 'create', 'token', name, '--duration=30m')
  if (!uid || !token) throw new Error('验收身份 ' + name + ' 缺少 UID 或令牌')
  return { account: { namespace, name, uid }, token }
}

function writeFixture(directory, identity, issued, selectedReaders) {
  function writeReader(name) {
    const { account, token } = issued.get(name)
    const path = join(directory, name + '.token')
    writeFileSync(path, token + '\n', { mode: 0o600, flag: 'wx' })
    return { bearer_token_file: path, service_account: account }
  }

  const profile = {
    credential_ref: 'fixture/live-k3s-inventory',
    credential_revision: revision,
    site,
    endpoint: identity.server,
    ca_pem: identity.ca,
    identity_namespace: anchor,
    identity_uid: identity.uid,
    namespaces: [namespace],
    ...writeReader('inventory-reader'),
  }
  for (const [key, name] of Object.entries(selectedReaders)) {
    const path = join(directory, name + '.json')
    writeFileSync(path, JSON.stringify({
      cloud_identity: 'kubernetes-site:' + identity.uid + ':' + site,
      credential_revision: revision,
      ...writeReader(name),
    }), { mode: 0o600, flag: 'wx' })
    profile[key] = path
  }
  const path = join(directory, 'fixture.json')
  writeFileSync(path, JSON.stringify({ profile, git_version: identity.version }), { mode: 0o600, flag: 'wx' })
  return path
}

function main() {
  const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      'only-storage-classes': { type: 'boolean' },
      'only-volume-snapshots': { type: 'boolean' },
    },
  })
  if (values.help) {
    console.log('用法：node kubernetes-site-inventory-fixture.mjs <kubeconfig> <新输出目录> [--only-storage-classes | --only-volume-snapshots]')
    return
  }
  if (positionals.length !== 2 || (values['only-storage-classes'] && values['only-volume-snapshots'])) {
    throw new Error('请提供专用 kubeconfig 和新输出目录，专项模式只能选择一个')
  }
  let selected = readers
  if (values['only-storage-classes']) selected = { storage_class_reader: 'storage-class-reader' }
  if (values['only-volume-snapshots']) selected = { volume_snapshot_reader: 'volume-snapshot-reader' }

  const kubeconfig = realpathSync(positionals[0])
  const requested = resolve(positionals[1])
  const parent = realpathSync(dirname(requested))
  const directory = join(parent, basename(requested))
  if (existsSync(directory)) throw new Error('需要位于现有私有父目录内的全新输出目录')
  const info = statSync(parent)
  if (!info.isDirectory() || info.uid !== process.geteuid() || (info.mode & 0o077)) {
    throw new Error('夹具父目录必须由当前用户独占')
  }
  const cache = mkdtempSync(join(parent, 'kubectl-'))
  let identity
  let issued
  try {
    const kubectl = (...args) => query(kubeconfig, cache, ...args)
    identity = prepareCluster(kubectl)
    issued = new Map(['inventory-reader', ...Object.values(selected)].map((name) => [name, issueReader(kubectl, name)]))
  } finally {
    rmSync(cache, { recursive: true, force: true })
  }
  if (new Set([...issued.values()].map(({ token }) => token)).size !== issued.size) {
    throw new Error('专项读取身份必须具有独立令牌')
  }

  mkdirSync(directory, { mode: 0o700 })
  try {
    console.log(writeFixture(directory, identity, issued, selected))
  } catch (error) {
    rmSync(directory, { recursive: true, force: true })
    throw error
  }
}

try {
  main()
} catch (error) {
  console.error(error.code ? '无法读取集群元数据或写入私有验收夹具' : error.message)
  process.exitCode = 1
}
