import { translate } from '../../shared/i18n/runtime'
import { adminProps, isAdmin, noProps, projectProps } from './project-context'
import { projectPage } from './project-page'

export const governanceRoutes = {
  'project-members': projectPage(translate('ui.project_members'), () => import('../../features/governance/members/ProjectMembersPage'),
    (context) => ({ ...projectProps(context), currentPrincipal: context.session.profile.principal }), { allowed: isAdmin }),
  'service-accounts': projectPage(translate('ui.service_accounts'), () => import('../../features/governance/service-accounts/ServiceAccountsPage'),
    (context) => ({ ...projectProps(context), currentPrincipal: context.session.profile.principal }), { allowed: isAdmin }),
  'bucket-protection': projectPage(translate('ui.bucket_protection'), () => import('../../features/governance/buckets/BucketProtectionPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters,
      assetLink: ({ id, account }: { id: string; account: string }) =>
        context.link('assets', new URLSearchParams({ q: id, account, kind: 'object-bucket' }).toString()),
    })),
  'database-protection': projectPage(translate('ui.database_recovery_protection'), () => import('../../features/governance/databases/DatabaseProtectionPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters,
      assetLink: ({ id, account, region }: { id: string; account: string; region: string }) =>
        context.link('assets', new URLSearchParams({ q: id, account, region, kind: 'database-instance' }).toString()),
    })),
  'cache-protection': projectPage(translate('ui.cache_protection_title'), () => import('../../features/governance/caches/CacheProtectionPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters,
      assetLink: ({ id, account, region }: { id: string; account: string; region: string }) =>
        context.link('assets', new URLSearchParams({ q: id, account, region, kind: 'cache-instance' }).toString()),
    })),
  'inventory-freshness': projectPage(translate('ui.inventory_freshness'), () => import('../../features/governance/freshness/InventoryFreshnessPage'),
    (context) => ({ ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters })),
  'power-drift': projectPage(translate('ui.project_instance_power_drift'), () => import('../../features/governance/power-drift/PowerDriftPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters,
      assetLink: ({ id, account, region }: { id: string; account: string; region: string }) =>
        context.link('assets', new URLSearchParams({ q: id, account, region, kind: 'instance' }).toString()),
    })),
  alerts: projectPage(translate('ui.project_alerts'), () => import('../../features/alerts/AlertsPage'), adminProps, {
    loadCollection: () => import('../../features/alerts/collection').then(({ alertsCollection }) => alertsCollection),
  }),
  'idle-instances': projectPage(translate('ui.idle_instance_analysis'), () => import('../../features/governance/idle/IdleInstancesPage'), noProps, {
    loadCollection: () => import('../../features/governance/idle/collection').then(({ idleCollection }) => idleCollection),
  }),
  'idle-resources': projectPage(translate('ui.idle_resource_analysis'), () => import('../../features/governance/idle-resources/IdleResourcesPage'),
    (context) => ({ assetLink: ({ id, account, region, kind }: { id: string; account: string; region: string; kind: string }) =>
      context.link('assets', new URLSearchParams({ q: id, account, region, kind }).toString()) }), {
    loadCollection: () => import('../../features/governance/idle-resources/collection').then(({ idleResourceCollection }) => idleResourceCollection),
  }),
  'tag-compliance': projectPage(translate('ui.tag_compliance'), () => import('../../features/governance/tags/TagCompliancePage'),
    (context) => ({ ...projectProps(context), ...adminProps(context) })),
  'ticket-policy': projectPage(translate('ui.change_ticket_policy'), () => import('../../features/governance/change-tickets/TicketPolicyPage'),
    projectProps, { allowed: isAdmin }),
}
