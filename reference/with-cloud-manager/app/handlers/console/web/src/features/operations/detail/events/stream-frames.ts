import { operationEventSchema, type OperationEvent } from './schema'

const maxFrameLength = 8192

type OperationFrame = { kind: 'operation'; event: OperationEvent } | { kind: 'access-revoked' }

function operationFrame(lines: string[]): OperationFrame | undefined {
  let id: string | undefined
  let name: string | undefined
  const data: string[] = []
  for (const line of lines) {
    const colon = line.indexOf(':')
    const field = colon < 0 ? line : line.slice(0, colon)
    const value = colon < 0 ? '' : line.slice(colon + 1).replace(/^ /, '')
    if (field === 'id') {
      if (id !== undefined) throw new Error('duplicate stream ID')
      id = value
    } else if (field === 'event') {
      if (name !== undefined) throw new Error('duplicate stream event name')
      name = value
    } else if (field === 'data') {
      data.push(value)
    }
  }
  if (name === 'access-revoked') return { kind: name }
  if (name !== 'operation') return undefined
  const event = operationEventSchema.parse(JSON.parse(data.join('\n')))
  if (id !== event.sequence || BigInt(event.sequence) > 9223372036854775807n) throw new Error('invalid stream sequence')
  return { kind: name, event }
}

export async function* operationFrames(body: ReadableStream<Uint8Array>): AsyncGenerator<OperationFrame> {
  const reader = body.getReader()
  const decoder = new TextDecoder('utf-8', { fatal: true })
  let pending = ''
  let lines: string[] = []
  let size = 0
  let previousEndedWithCR = false
  try {
    for (;;) {
      const chunk = await reader.read().catch(() => undefined)
      if (!chunk || chunk.done) return
      const text = decoder.decode(chunk.value, { stream: true })
      if (text.length === 0) continue
      let offset = previousEndedWithCR && text[0] === '\n' ? 1 : 0
      const newline = /\r\n|[\r\n]/g
      newline.lastIndex = offset
      for (const end of text.matchAll(newline)) {
        const line = pending + text.slice(offset, end.index)
        pending = ''
        offset = end.index + end[0].length
        if (line === '') {
          const frame = operationFrame(lines)
          lines = []
          size = 0
          if (frame) yield frame
        } else {
          size += line.length + 1
          if (size > maxFrameLength) throw new Error('operation stream frame exceeds limit')
          lines.push(line)
        }
      }
      pending += text.slice(offset)
      if (size + pending.length > maxFrameLength) throw new Error('operation stream frame exceeds limit')
      previousEndedWithCR = text.endsWith('\r')
    }
  } finally {
    await reader.cancel().catch(() => undefined)
    reader.releaseLock()
  }
}
