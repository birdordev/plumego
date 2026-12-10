export type WorkspaceReadIntent = {
  id: string
  workspace: string
  generation: string
  action: 'list' | 'read'
  path: string
  after?: string
}

export type WorkspaceEnvelope = { public_key: string; nonce: string; data: string }

export async function createWorkspaceKey() {
  const keys = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits'])
  const raw = await crypto.subtle.exportKey('raw', keys.publicKey)
  return { publicKey: btoa(String.fromCharCode(...new Uint8Array(raw))), privateKey: keys.privateKey }
}

function decodeBase64(value: string): Uint8Array<ArrayBuffer> {
  return Uint8Array.from(atob(value), (part) => part.charCodeAt(0))
}

export async function openWorkspaceResult(privateKey: CryptoKey, intent: WorkspaceReadIntent, envelope: WorkspaceEnvelope) {
  const peer = await crypto.subtle.importKey('raw', decodeBase64(envelope.public_key), { name: 'ECDH', namedCurve: 'P-256' }, false, [])
  const shared = await crypto.subtle.deriveBits({ name: 'ECDH', public: peer }, privateKey, 256)
  const secret = await crypto.subtle.importKey('raw', shared, 'HKDF', false, ['deriveKey'])
  const info = new TextEncoder().encode(['plumego.workspace.read.v1', intent.id, intent.workspace, intent.generation,
    intent.action, intent.path, intent.after ?? ''].join('\x00'))
  const key = await crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt: new Uint8Array(0), info }, secret,
    { name: 'AES-GCM', length: 256 }, false, ['decrypt'])
  const bytes = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: decodeBase64(envelope.nonce), additionalData: info }, key,
    decodeBase64(envelope.data))
  return JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) as unknown
}

export function decodeWorkspaceText(text: string) {
  return new TextDecoder('utf-8', { fatal: true }).decode(decodeBase64(text))
}
