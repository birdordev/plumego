import { translate } from '@/shared/i18n/runtime'
import { validWorkspaceTarget } from './workspace-path'

type Write = (chunk: Uint8Array<ArrayBuffer>) => Promise<void>
export type ZipSource = { name: string; size: number; copy: (write: Write) => Promise<void> }

const crcTable = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let i = 0; i < 8; i++) n = (n >>> 1) ^ ((n & 1) ? 0xedb88320 : 0)
  return n
})

function invalid(): never {
  throw new Error(translate('workspace_files.zip_invalid'))
}

export function checkZipNames(names: string[]) {
  const seen = new Set<string>()
  for (const name of names) {
    const key = name.normalize('NFC').toUpperCase()
    if (!validWorkspaceTarget(name) || name.includes('/') || /[<>:"|?*]|[. ]$/u.test(name) ||
      /^(con|prn|aux|nul|com[1-9]|lpt[1-9])([.]|$)/iu.test(name) ||
      Array.from(name).some((char) => char.charCodeAt(0) < 32) || seen.has(key)) invalid()
    seen.add(key)
  }
}

// ZIP32 使用 UTF-8 文件名和数据描述符，写入时只保留中央目录。
export async function writeWorkspaceZip(files: ZipSource[], write: Write) {
  checkZipNames(files.map(({ name }) => name))
  if (!files.length || files.length >= 0xffff) invalid()
  let offset = 0
  const central: Uint8Array<ArrayBuffer>[] = []
  for (const file of files) {
    const name = new TextEncoder().encode(file.name)
    if (!Number.isSafeInteger(file.size) || file.size < 0 || offset + file.size + 46 + name.length >= 0xffffffff) invalid()
    const local = new Uint8Array(30 + name.length)
    const header = new DataView(local.buffer)
    header.setUint32(0, 0x04034b50, true)
    header.setUint16(4, 20, true)
    header.setUint16(6, 0x0808, true)
    header.setUint16(12, 33, true)
    header.setUint16(26, name.length, true)
    local.set(name, 30)
    await write(local)

    let crc = 0xffffffff
    let size = 0
    await file.copy(async (chunk) => {
      size += chunk.length
      if (size > file.size) invalid()
      for (let i = 0; i < chunk.length; i++) crc = (crc >>> 8) ^ crcTable[(crc ^ chunk[i]) & 255]
      await write(chunk)
    })
    if (size !== file.size) invalid()
    const descriptor = new Uint8Array(16)
    const fields = new DataView(descriptor.buffer)
    fields.setUint32(0, 0x08074b50, true)
    fields.setUint32(4, ~crc, true)
    fields.setUint32(8, size, true)
    fields.setUint32(12, size, true)
    await write(descriptor)

    const record = new Uint8Array(46 + name.length)
    const index = new DataView(record.buffer)
    index.setUint32(0, 0x02014b50, true)
    index.setUint16(4, 20, true)
    record.set(local.subarray(4, 14), 6)
    record.set(descriptor.subarray(4), 16)
    index.setUint16(28, name.length, true)
    index.setUint32(42, offset, true)
    record.set(name, 46)
    central.push(record)
    offset += local.length + size + descriptor.length
  }
  const length = central.reduce((sum, entry) => sum + entry.length, 0)
  if (offset + length + 22 >= 0xffffffff) invalid()
  for (const record of central) await write(record)
  const end = new Uint8Array(22)
  const footer = new DataView(end.buffer)
  footer.setUint32(0, 0x06054b50, true)
  footer.setUint16(8, files.length, true)
  footer.setUint16(10, files.length, true)
  footer.setUint32(12, length, true)
  footer.setUint32(16, offset, true)
  await write(end)
}
