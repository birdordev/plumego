export function validateLocales<T extends string>(defaultLocale: T, supported: readonly T[]): readonly T[]
export function resolveLocale<T extends string>(requested: readonly (string | null | undefined)[], supported: readonly T[], fallback: T): T
