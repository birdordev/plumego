const blockSize = 64
const readSize = 1024 * 1024

// FIPS 180-4 第 4.2.2 节定义的 SHA-256 轮常量。
const round = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
])

function rotateRight(word: number, bits: number) {
  return (word >>> bits) | (word << (32 - bits))
}

function compressBlocks(state: Uint32Array, schedule: Uint32Array, bytes: Uint8Array) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  for (let offset = 0; offset + blockSize <= view.byteLength; offset += blockSize) {
    for (let i = 0; i < 16; i++) schedule[i] = view.getUint32(offset + i * 4)
    for (let i = 16; i < 64; i++) {
      const earlier = schedule[i - 15]
      const later = schedule[i - 2]
      const sigma0 = rotateRight(earlier, 7) ^ rotateRight(earlier, 18) ^ (earlier >>> 3)
      const sigma1 = rotateRight(later, 17) ^ rotateRight(later, 19) ^ (later >>> 10)
      schedule[i] = schedule[i - 16] + sigma0 + schedule[i - 7] + sigma1
    }
    let a = state[0], b = state[1], c = state[2], d = state[3]
    let e = state[4], f = state[5], g = state[6], h = state[7]
    for (let i = 0; i < 64; i++) {
      const sum1 = rotateRight(e, 6) ^ rotateRight(e, 11) ^ rotateRight(e, 25)
      const choose = (e & f) ^ (~e & g)
      const temp1 = h + sum1 + choose + round[i] + schedule[i]
      const sum0 = rotateRight(a, 2) ^ rotateRight(a, 13) ^ rotateRight(a, 22)
      const majority = (a & b) ^ (a & c) ^ (b & c)
      h = g
      g = f
      f = e
      e = (d + temp1) >>> 0
      d = c
      c = b
      b = a
      a = (temp1 + sum0 + majority) >>> 0
    }
    state[0] += a
    state[1] += b
    state[2] += c
    state[3] += d
    state[4] += e
    state[5] += f
    state[6] += g
    state[7] += h
  }
}

export async function workspaceFileSHA256(file: Blob, signal: AbortSignal, progress?: (bytes: number) => void) {
  signal.throwIfAborted()
  const state = new Uint32Array([0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19])
  const schedule = new Uint32Array(64)
  const tail = new Uint8Array(blockSize * 2)
  const remaining = file.size % blockSize
  for (let offset = 0; offset < file.size; offset += readSize) {
    signal.throwIfAborted()
    const end = Math.min(file.size, offset + readSize)
    const bytes = new Uint8Array(await file.slice(offset, end).arrayBuffer())
    signal.throwIfAborted()
    if (bytes.byteLength !== end - offset) throw new DOMException('Source file size changed', 'NotReadableError')
    compressBlocks(state, schedule, bytes)
    if (end === file.size && remaining) tail.set(bytes.subarray(bytes.byteLength - remaining))
    progress?.(end)
  }
  signal.throwIfAborted()
  const padded = tail.subarray(0, remaining < 56 ? blockSize : blockSize * 2)
  padded[remaining] = 0x80
  const view = new DataView(padded.buffer, 0, padded.byteLength)
  view.setUint32(view.byteLength - 8, Math.floor(file.size / (2 ** 29)))
  view.setUint32(view.byteLength - 4, file.size * 8)
  compressBlocks(state, schedule, padded)
  return Array.from(state, (word) => word.toString(16).padStart(8, '0')).join('')
}
