import { translate } from '@/shared/i18n/runtime'
import { projectCanExecute } from '@/features/session/project'
import type { Session } from '@/features/session/store'
import { adminProps, consoleFlags, isAdmin, noProps, projectProps } from './project-context'
import { projectPage } from './project-page'

function hasConsole(session: Session) {
  const { nativeConsole, nativeSerial } = consoleFlags(session)
  return nativeConsole || nativeSerial
}

export const resourceRoutes = {
  overview: projectPage(translate('ui.project_overview'), () => import('@/features/overview/OverviewPage'),
    (context) => ({ ...projectProps(context), ...adminProps(context),
      link: context.link, expireSession: context.expireSession,
    })),
  'cloud-accounts': projectPage(translate('ui.cloud_accounts'), () => import('@/features/accounts/AccountsPage'),
    (context) => ({ ...projectProps(context), project: context.session.project.id,
      projects: context.session.profile.projects.filter(({ id, role }) => role === 'admin' && id !== context.session.project.id).map(({ id }) => id),
    }), { allowed: isAdmin }),
  assets: projectPage(translate('ui.inventory'), () => import('@/features/assets/inventory/AssetsPage'),
    ({ session, openSelectedBatch }) => ({
      canExecute: projectCanExecute(session), ...consoleFlags(session), onBatch: openSelectedBatch,
    }), {
      loadCollection: () => import('@/features/assets/inventory/collection').then(({ assetsCollection }) => assetsCollection),
    }),
  'local-runtime': projectPage(translate('ui.local_connectors'), () => import('@/features/local-runtime/LocalRuntimePage'),
    (context) => ({ ...projectProps(context), filters: context.filters })),
  'pod-monitor': projectPage(translate('pod.title'), () => import('@/features/pod-monitor/PodMonitorPage'),
    (context) => ({ ...projectProps(context), ...adminProps(context), project: context.session.project.id,
      filters: context.filters, commitFilters: context.commitFilters })),
  'container-monitor': projectPage(translate('container_monitor.title'), () => import('@/features/container-monitor/ContainerMonitorPage'),
    (context) => ({ ...projectProps(context), ...adminProps(context), project: context.session.project.id,
      filters: context.filters, commitFilters: context.commitFilters })),
  'container-operations': projectPage(translate('container_operations.title'),
    () => import('@/features/local-runtime/container-operations/ContainerOperationsPage'),
    (context) => ({ ...projectProps(context), ...adminProps(context), project: context.session.project.id,
      filters: context.filters, commitFilters: context.commitFilters })),
  kvm: projectPage(translate('ui.kvm_operations'), () => import('@/features/kvm/KVMPage'),
    ({ session }) => ({ role: session.project.role, principal: session.profile.principal }), {
      loadCollection: () => import('@/features/kvm/collection').then(({ kvmCollection }) => kvmCollection),
    }),
  'service-catalog': projectPage(translate('ui.service_catalog'), () => import('@/features/catalog/CatalogPage'), adminProps, {
    loadCollection: () => import('@/features/catalog/collection').then(({ catalogCollection }) => catalogCollection),
  }),
  'console-grants': projectPage(translate('ui.native_console'), () => import('@/features/native-console/grants/GrantsPage'), noProps, {
    allowed: hasConsole,
    loadCollection: () => import('@/features/native-console/grants/collection').then(({ grantsCollection }) => grantsCollection),
  }),
}
