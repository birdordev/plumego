import { hostRestartFilterFields } from '@/shared/navigation/host-restart-history'
import type { View } from '../routes/registry'

const fields: Partial<Record<View, readonly string[]>> = {
  'site-hosts': ['connector'],
  'site-kiri': ['connector'],
  'site-clusters': ['connector'],
  'site-k3s': ['connector'],
  'site-compose': ['connector'],
  'site-web': ['connector'],
  'site-git': ['connector'],
  'site-preview': ['connector'],
  'site-machines': ['connector'],
  'site-templates': ['connector'],
  'site-domains': ['connector'],
  'site-share': ['connector'],
  'site-databases': ['connector'],
  'site-files': ['connector'],
  'site-backup': ['connector'],
  'site-store': ['connector'],
  assets: ['q', 'account', 'region', 'kind', 'ownership'],
  'local-runtime': ['connector', 'certificate_source', 'traffic_site', 'operation', 'delivery', ...hostRestartFilterFields],
  'pod-monitor': ['cluster', 'namespace', 'connector', 'state', 'q', 'node', 'window', 'uid', 'owner', 'sort'],
  'container-monitor': ['connector', 'engine', 'compose_project', 'state', 'q', 'window', 'uid'],
  'container-operations': ['connector', 'runtime'],
  kvm: ['kind', 'site'],
  operations: ['account', 'region', 'status', 'queue_issue', 'review'],
  'recovery-ledger': ['connector', 'target', 'kind', 'status', 'outcome', 'from', 'through'],
  'management-takeovers': ['account', 'region', 'kind'],
  'management-takeover-history': ['account', 'region', 'kind', 'status'],
  alerts: ['status', 'rule'],
  audit: ['category', 'account', 'subject_id', 'from', 'until'],
  'idle-instances': ['state', 'account', 'region'],
  'idle-resources': ['kind', 'account', 'region'],
  'inventory-freshness': ['scope', 'provider', 'account', 'state', 'dispatch_state', 'order', 'window_seconds'],
  'power-drift': ['account', 'region'],
  'bucket-protection': ['provider', 'account', 'location', 'finding', 'window_seconds'],
  'database-protection': ['provider', 'account', 'region', 'finding', 'window_seconds', 'max_age_seconds'],
  'cache-protection': ['provider', 'account', 'region', 'finding', 'window_seconds', 'max_age_seconds'],
  'billing-summary': ['from', 'through', 'source', 'currency', 'provider', 'missing_only'],
  'project-allocation': ['period', 'source', 'currency', 'provider'],
  billing: ['account', 'period', 'source', 'revision'],
  'project-budget': ['period', 'source', 'currency', 'basis', 'center'],
}


export function filterQuery(view: View, query: URLSearchParams, prefix = '') {
  const result = new URLSearchParams()
  for (const field of fields[view] ?? []) {
    const [value, ...duplicates] = query.getAll(prefix + field)
    if (value && !duplicates.length && value.length <= 512 && !value.includes('\0')) result.set(field, value)
  }
  return result.toString()
}
