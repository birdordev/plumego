import type { Session } from '@/features/session/store'
import { billingRoutes } from './billing'
import { governanceRoutes } from './governance'
import { operationRoutes } from './operations'
import { resourceRoutes } from './resources'

export const routes = {
  overview: resourceRoutes.overview,
  assets: resourceRoutes.assets,
  'cloud-accounts': resourceRoutes['cloud-accounts'],
  kvm: resourceRoutes.kvm,
  'pod-monitor': resourceRoutes['pod-monitor'],
  'container-monitor': resourceRoutes['container-monitor'],
  'container-operations': resourceRoutes['container-operations'],
  'local-runtime': resourceRoutes['local-runtime'],
  operations: operationRoutes.operations,
  'recovery-ledger': operationRoutes['recovery-ledger'],
  'management-takeovers': operationRoutes['management-takeovers'],
  'management-takeover-history': operationRoutes['management-takeover-history'],
  'service-catalog': resourceRoutes['service-catalog'],
  alerts: governanceRoutes.alerts,
  'inventory-freshness': governanceRoutes['inventory-freshness'],
  'power-drift': governanceRoutes['power-drift'],
  'bucket-protection': governanceRoutes['bucket-protection'],
  'database-protection': governanceRoutes['database-protection'],
  'cache-protection': governanceRoutes['cache-protection'],
  'console-grants': resourceRoutes['console-grants'],
  batch: operationRoutes.batch,
  audit: operationRoutes.audit,
  billing: billingRoutes.billing,
  'billing-summary': billingRoutes['billing-summary'],
  'project-allocation': billingRoutes['project-allocation'],
  'billing-close': billingRoutes['billing-close'],
  'billing-budget': billingRoutes['billing-budget'],
  'project-budget': billingRoutes['project-budget'],
  'idle-instances': governanceRoutes['idle-instances'],
  'idle-resources': governanceRoutes['idle-resources'],
  'tag-compliance': governanceRoutes['tag-compliance'],
  'ticket-policy': governanceRoutes['ticket-policy'],
  'project-members': governanceRoutes['project-members'],
  'service-accounts': governanceRoutes['service-accounts'],
  'billing-allocation': billingRoutes['billing-allocation'],
}

export type View = keyof typeof routes
export type PageView = Exclude<View, 'batch'>

export function canOpenView(view: View, session: Session) {
  const route = routes[view]
  return !('allowed' in route) || (route.allowed?.(session) ?? true)
}

export function collectionLoaderFor(view: View) {
  const route = routes[view]
  return 'loadCollection' in route ? route.loadCollection : undefined
}
