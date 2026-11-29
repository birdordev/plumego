const placeholder = /(?<!\{)\{\{(0|[1-9]\d*)}}(?!})/g

export function messageArity(message) {
  const positions = new Set(Array.from(message.matchAll(placeholder), ([, index]) => Number(index)))
  const remainder = message.replace(placeholder, '')
  if (!remainder.includes('{{') && !remainder.includes('}}') &&
    [...positions].every((index) => index < positions.size)) {
    return positions.size
  }
}

export function renderMessage(message, values) {
  return message.replace(placeholder, (match, index) =>
    Number(index) < values.length ? String(values[Number(index)]) : match)
}

export function renderMessageParts(message, values) {
  const parts = []
  let offset = 0
  for (const match of message.matchAll(placeholder)) {
    const [token, index] = match
    if (match.index > offset) parts.push(message.slice(offset, match.index))
    parts.push(Number(index) < values.length ? values[Number(index)] : token)
    offset = match.index + token.length
  }
  if (offset < message.length) parts.push(message.slice(offset))
  return parts
}
