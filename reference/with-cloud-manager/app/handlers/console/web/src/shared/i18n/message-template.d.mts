export function messageArity(message: string): number | undefined
export function renderMessage(message: string, values: readonly unknown[]): string
export function renderMessageParts<T>(message: string, values: readonly T[]): (string | T)[]
