export function resolveLocale<T extends string>(requested: readonly (string | null | undefined)[], supported: readonly T[], fallback: T): T
