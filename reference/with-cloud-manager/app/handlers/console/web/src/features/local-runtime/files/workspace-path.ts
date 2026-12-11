const encoder = new TextEncoder()

export function validWorkspaceTarget(path: string) {
  return encoder.encode(path).byteLength <= 512 && path.split('/').every((part) =>
    part.length > 0 && !part.startsWith('.') && encoder.encode(part).byteLength <= 128 && !/[\\\r\n\u0000]/u.test(part))
}
