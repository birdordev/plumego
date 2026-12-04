import { collectionReader } from '@/shared/collection/read-page'
import { request } from '@/features/session/client'
import { operationPageSchema } from './schema'

export const readPage = collectionReader(request, '/operations', operationPageSchema, 'cursor')
