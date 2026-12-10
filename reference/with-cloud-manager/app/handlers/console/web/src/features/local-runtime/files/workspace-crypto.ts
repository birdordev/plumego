export type WorkspaceReadIntent = {
  id: string
  workspace: string
  generation: string
  action: 'list' | 'read' | 'range' | 'digest'
  path: string
  after?: string
  filter?: string
  descending?: boolean
  offset?: number
  revision?: string
}

export type WorkspaceEnvelope = { public_key: string; nonce: string; data: string }

const workspaceRoute = /^\/v1\/tenants\/([^/]+)\/projects\/([^/]+)\/local-connectors\/([^/]+)\/file-workspaces$/u

export function workspaceScope(target: string) {
  return workspaceRoute.exec(target)?.slice(1).map(decodeURIComponent)
}

export async function workspaceSHA256(bytes: Uint8Array<ArrayBuffer>) {
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
  return Array.from(digest, (byte) => byte.toString(16).padStart(2, '0')).join('')
}

function encodeBase64(bytes: Uint8Array) {
  let raw = ''
  for (const byte of bytes) raw += String.fromCharCode(byte)
  return btoa(raw)
}

export async function createWorkspaceKey() {
  const keys = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits'])
  const raw = await crypto.subtle.exportKey('raw', keys.publicKey)
  return { publicKey: encodeBase64(new Uint8Array(raw)), privateKey: keys.privateKey }
}

export function decodeBase64(value: string): Uint8Array<ArrayBuffer> {
  return Uint8Array.from(atob(value), (part) => part.charCodeAt(0))
}

async function workspaceKey(privateKey: CryptoKey, publicKey: Uint8Array<ArrayBuffer>, info: Uint8Array<ArrayBuffer>, usage: 'encrypt' | 'decrypt') {
  const peer = await crypto.subtle.importKey('raw', publicKey, { name: 'ECDH', namedCurve: 'P-256' }, false, [])
  const shared = await crypto.subtle.deriveBits({ name: 'ECDH', public: peer }, privateKey, 256)
  const secret = await crypto.subtle.importKey('raw', shared, 'HKDF', false, ['deriveKey'])
  return crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt: new Uint8Array(0), info }, secret,
    { name: 'AES-GCM', length: 256 }, false, [usage])
}

export async function sealWorkspaceBody(recipient: Uint8Array<ArrayBuffer>, info: Uint8Array<ArrayBuffer>, body: Uint8Array<ArrayBuffer>): Promise<WorkspaceEnvelope> {
  const sender = await createWorkspaceKey()
  const key = await workspaceKey(sender.privateKey, recipient, info, 'encrypt')
  const nonce = crypto.getRandomValues(new Uint8Array(12))
  const data = await crypto.subtle.encrypt({ name: 'AES-GCM', iv: nonce, additionalData: info }, key, body)
  return { public_key: sender.publicKey, nonce: encodeBase64(nonce), data: encodeBase64(new Uint8Array(data)) }
}

export async function openWorkspaceResult(privateKey: CryptoKey, intent: WorkspaceReadIntent, envelope: WorkspaceEnvelope) {
  const fields = ['plumego.workspace.read.v1', intent.id, intent.workspace, intent.generation, intent.action, intent.path, intent.after ?? '']
  if (intent.action === 'range') {
    fields[0] = 'plumego.workspace.range.v1'
    fields.push(String(intent.offset ?? 0), intent.revision ?? '')
  }
  if (intent.filter || intent.descending) {
    fields[0] = 'plumego.workspace.read.v2'
    fields.push(intent.filter ?? '', String(intent.descending ?? false))
  }
  const info = new TextEncoder().encode(fields.join('\x00'))
  const key = await workspaceKey(privateKey, decodeBase64(envelope.public_key), info, 'decrypt')
  const bytes = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: decodeBase64(envelope.nonce), additionalData: info }, key,
    decodeBase64(envelope.data))
  return JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) as unknown
}

export function decodeWorkspaceText(text: string) {
  return new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(decodeBase64(text))
}
