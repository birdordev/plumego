import { translate } from '../../shared/i18n/runtime'
import { consoleFlags, isAdmin, noProps } from './project-context'
import { projectPage } from './project-page'

export const operationRoutes = {
  operations: projectPage(translate('ui.operations_history'), () => import('../../features/operations/history/OperationsPage'), noProps, {
    loadCollection: () => import('../../features/operations/history/collection').then(({ operationsCollection }) => operationsCollection),
  }),
  batch: { title: translate('ui.batch_operations') },
  audit: projectPage(translate('ui.project_audit'), () => import('../../features/audit/AuditPage'), ({ session }) => consoleFlags(session), {
    allowed: isAdmin,
    loadCollection: () => import('../../features/audit/collection').then(({ auditCollection }) => auditCollection),
  }),
}
