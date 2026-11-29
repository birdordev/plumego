const placeholder = /(?<!\{)\{\{(0|[1-9]\d*)}}(?!})/g

export function hasMessageArity(message, arity) {
  const positions = new Set(Array.from(message.matchAll(placeholder), ([, index]) => Number(index)))
  const remainder = message.replace(placeholder, '')
  return !remainder.includes('{{') && !remainder.includes('}}') &&
    positions.size === arity && [...positions].every((index) => index < arity)
}

export function renderMessage(message, values) {
  return message.replace(placeholder, (match, index) =>
    Number(index) < values.length ? String(values[Number(index)]) : match)
}
