import { translate } from '@/shared/i18n/runtime'
import { adminProps, consoleFlags, isAdmin, projectProps } from './project-context'
import { projectPage } from './project-page'

export const operationRoutes = {
  operations: projectPage(translate('ui.operations_history'), () => import('@/features/operations/history/OperationsPage'),
    ({ session }) => ({ canReview: session.project.role === 'approver' }), {
      loadCollection: () => import('@/features/operations/history/collection').then(({ operationsCollection }) => operationsCollection),
    }),
  'recovery-ledger': projectPage(translate('recovery_ledger.title'),
    () => import('@/features/local-runtime/recovery-ledger/RecoveryLedgerPage'),
    (context) => ({ ...projectProps(context), ...adminProps(context), project: context.session.project.id,
      tenant: context.session.profile.tenant, filters: context.filters, commitFilters: context.commitFilters })),
  batch: { title: translate('ui.batch_operations') },
  'management-takeovers': projectPage(translate('ui.management_takeover_inbox'),
    () => import('@/features/assets/management/inbox/TakeoverInboxPage'),
    ({ session }) => ({ canReview: session.project.role === 'approver' }), {
      allowed: ({ project }) => project.role === 'admin' || project.role === 'approver',
      loadCollection: () => import('@/features/assets/management/inbox/collection')
        .then(({ managementTakeoverCollection }) => managementTakeoverCollection),
    }),
  'management-takeover-history': projectPage(translate('ui.management_takeover_history'),
    () => import('@/features/assets/management/history/TakeoverHistoryPage'), () => ({}), {
      allowed: ({ project }) => project.role === 'admin' || project.role === 'approver',
      loadCollection: () => import('@/features/assets/management/history/collection')
        .then(({ managementTakeoverHistory }) => managementTakeoverHistory),
    }),
  audit: projectPage(translate('ui.project_audit'), () => import('@/features/audit/AuditPage'), ({ session }) => consoleFlags(session), {
    allowed: isAdmin,
    loadCollection: () => import('@/features/audit/collection').then(({ auditCollection }) => auditCollection),
  }),
}
