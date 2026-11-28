import { createRequester } from '../../shared/api/requests'
import { sessionSnapshot, tenantProfileSnapshot } from './store'

export const request = createRequester(() => (sessionSnapshot()?.profile ?? tenantProfileSnapshot())?.csrf)
