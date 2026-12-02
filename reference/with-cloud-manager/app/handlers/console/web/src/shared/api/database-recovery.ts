import { z } from 'zod'

export const recoveryDatabaseNames = z.array(z.string().refine((name) =>
  name.length > 0 && name.trim() === name && [...name].length <= 128 && !/\p{Cc}/u.test(name),
)).min(1).max(32).refine((names) => new Set(names).size === names.length)
