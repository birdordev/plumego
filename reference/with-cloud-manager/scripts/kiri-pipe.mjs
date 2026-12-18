// Windows 端仅打开本机管道。WSL 端每条连接独立启动一个转发进程，不监听 TCP。
import { createServer, createConnection } from 'node:net'
import { execFileSync, spawn } from 'node:child_process'
import { lstatSync } from 'node:fs'
import { isAbsolute, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'
import { pipeline } from 'node:stream'

const [name, socket, node, ...extra] = process.argv.slice(2)
if (!/^[a-zA-Z0-9_-]{1,80}$/.test(name || '') || extra.length) throw Error('需要本机管道短名')
if (process.platform === 'win32') {
  if (socket || node) throw Error('Windows 端仅接收管道名')
  const pipe = createConnection('\\\\.\\pipe\\' + name)
  const close = err => { if (err) process.exitCode = 1; pipe.destroy(); process.stdin.destroy() }
  pipeline(process.stdin, pipe, close)
  pipeline(pipe, process.stdout, close)
} else {
  if (!isAbsolute(socket) || !isAbsolute(node) || !socket.endsWith('/run/docker.sock')) throw Error('需要本地套接字和 Windows Node 绝对路径')
  const dir = lstatSync(dirname(socket))
  if (!dir.isDirectory() || dir.uid !== process.getuid() || (dir.mode & 0o077)) throw Error('套接字目录必须私有')
  process.umask(0o077)
  const script = execFileSync('/usr/bin/wslpath', ['-w', fileURLToPath(import.meta.url)], { encoding: 'utf8' }).trim()
  const server = createServer(client => {
    const child = spawn(node, [script, name], { stdio: ['pipe', 'pipe', 'ignore'], windowsHide: true })
    const close = () => { client.destroy(); child.kill() }
    child.once('error', close)
    client.once('close', close)
    pipeline(client, child.stdin, err => { if (err) close() })
    pipeline(child.stdout, client, err => { if (err) close() })
  })
  server.maxConnections = 32
  server.listen(socket)
  for (const sig of ['SIGTERM','SIGINT']) process.once(sig, () => {
    server.close()
    process.exit(0)
  })
}
