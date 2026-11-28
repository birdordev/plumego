import { translate } from '../../../shared/i18n/runtime'
import type { Project } from '../../session/store'
import type { VMDetail } from '../schema'
import type { Migration } from './schema'

export const statuses = {
  pending: translate('ui.pending_approval'), approved: translate('ui.approved'), dispatched: translate('ui.issued'), source_departed: translate('ui.source_has_left'),
  completed: translate('ui.completed'), rejected: translate('ui.rejected'), aborted: translate('ui.terminated'),
} satisfies Record<Migration['status'], string>

export function canRequest(role: Project['role'], vm: VMDetail) {
  return role === 'admin' && vm.state === 'running' && vm.observation === 'running' &&
    Boolean(vm.shared_storage_pool_id && vm.image_id) && !vm.ipv4 && vm.capacity.gpu === 0
}

export function isActive(status: Migration['status']) {
  return status === 'pending' || status === 'approved' || status === 'dispatched' || status === 'source_departed'
}
