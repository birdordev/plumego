// 站点管理员在引擎所在主机显式执行。默认只读，不切换 Docker Context。
import { randomBytes } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { request } from 'node:http'
import { isAbsolute } from 'node:path'

const [action, socketPath, image, ...extra] = process.argv.slice(2)
const windows = process.platform === 'win32'
const prefix = '\\\\.\\pipe\\'
const pipeName = socketPath?.startsWith(prefix) ? socketPath.slice(prefix.length) : ''
const marker = 'plumego-kiri-identity'
const instance = 'dev.plumego.kiri.instance'
const limits = 'dev.plumego.kiri.limits'

function read(path) {
  return new Promise((resolve, reject) => {
    const req = request({ socketPath, path, signal: AbortSignal.timeout(10000) }, res => {
      let data = ''
      res.setEncoding('utf8')
      res.on('error', reject)
      res.on('data', chunk => {
        data += chunk
        if (data.length > 2 ** 20) res.destroy(new Error())
      })
      res.on('end', () => {
        if (res.statusCode === 404 && path.startsWith('/volumes/')) return resolve(null)
        if (res.statusCode !== 200) return reject(new Error())
        try { resolve(JSON.parse(data)) } catch (e) { reject(e) }
      })
    })
    req.on('error', reject)
    req.end()
  })
}

function docker(...args) {
  return execFileSync('docker', ['--host', windows ? 'npipe:////./pipe/' + pipeName : 'unix://' + socketPath, ...args], {
    env: { ...(windows ? {SystemRoot:process.env.SystemRoot,USERPROFILE:process.env.USERPROFILE}:{}), PATH: process.env.PATH, HOME: process.env.HOME },
    encoding: 'utf8', timeout: 30000, stdio: ['ignore', 'pipe', 'pipe'],
  }).trim()
}

async function inspect() {
  const info = await read('/info')
  if (info.ID !== 'kiri' || info.OperatingSystem !== 'Kiri' || info.DefaultRuntime !== 'kiri' ||
    info.OSType !== 'linux' || typeof info.KiriVersion !== 'string' || !/^[0-9][a-zA-Z0-9.-]{0,63}$/.test(info.KiriVersion)) throw new Error()
  return info
}

async function main() {
  if (!['status', 'enroll'].includes(action) || !socketPath || !isAbsolute(socketPath) || (windows && !/^[a-zA-Z0-9_-]{1,80}$/.test(pipeName)) ||
    extra.length || (image && (action !== 'enroll' || !/^sha256:[0-9a-f]{64}$/.test(image)))) {
    console.error('用法：node scripts/kiri-site.mjs status|enroll /绝对路径/docker.sock [sha256:本地探测镜像ID]')
    process.exitCode = 2
    return
  }
  const info = await inspect()
  let volume = await read('/volumes/' + marker)
  if (action === 'enroll') {
    if (volume || info.KiriStorageReadOnly || info.KiriStopped) throw new Error()
    const nonce = randomBytes(32).toString('hex')
    const args = ['volume', 'create', '--label', instance + '=' + nonce]
    if (image) {
      const values = docker('run', '--rm', '--pull=never', '--network=none', '--cap-drop=ALL',
        '--read-only', '--security-opt=no-new-privileges', '--cpu-period=100000', '--cpu-quota=50000',
        '--memory=128m', '--entrypoint=/bin/sh', image, '-ec',
        'cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max')
      if (values !== '50000 100000\n134217728' || (await inspect()).KiriVersion !== info.KiriVersion) throw new Error()
      args.push('--label', limits + '=' + info.KiriVersion)
    }
    docker(...args, marker)
    volume = await read('/volumes/' + marker)
    if (volume?.Labels?.[instance] !== nonce) throw new Error()
  }
  const enrolled = volume?.Name === marker && volume.Driver === 'local' && volume.Scope === 'local' &&
    /^[0-9a-f]{64}$/.test(volume.Labels?.[instance]) && !!Date.parse(volume.CreatedAt)
  console.log(JSON.stringify({ version: info.KiriVersion, enrolled, awake: info.KiriVmAwake,
    stopped: info.KiriStopped, read_only: info.KiriStorageReadOnly,
    limits_probed: enrolled && volume.Labels[limits] === info.KiriVersion }))
  if (!enrolled) process.exitCode = 1
}

main().catch(() => {
  console.error('无法核验 Kiri，请检查套接字、已有标记卷、引擎状态和探测镜像。')
  process.exitCode = 1
})
