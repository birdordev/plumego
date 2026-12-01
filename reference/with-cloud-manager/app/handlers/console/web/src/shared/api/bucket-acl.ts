import { z } from 'zod'

export const bucketACLState = z.enum(['no_public_grant', 'public_read', 'public_write', 'public_admin'])
