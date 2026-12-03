import { translate } from '../../shared/i18n/runtime'
export const kinds: Readonly<Partial<Record<string, string>>> = {
  'billing-budget': translate('ui.cloud_budget'),
  'billing-project-budget': translate('ui.project_budget'),
  'billing-cost-center-budget': translate('ui.project_budget_cost_center_budget'),
  instance: translate('ui.instance'),
  'bare-metal': translate('ui.naked_metal_servers'),
  volume: translate('ui.volume'),
  snapshot: translate('ui.a_cloud_screenshot'),
  network: translate('ui.network'),
  subnet: translate('ui.subnet'),
  'security-group': translate('ui.security_team'),
  'security-group-rule': translate('ui.security_team_rules'),
  'elastic-ip': translate('ui.elastic_ip'),
  'load-balancer': translate('ui.load_balance'),
  'dns-zone': translate('ui.dns_trust_area'),
  'database-instance': translate('ui.host_database'),
  'cache-instance': translate('ui.host_cache'),
  'kubernetes-cluster': translate('ui.kubernetes_cluster'),
  'kubernetes-node-pools': translate('ui.kubernetes_node_pool'),
  'kubernetes-workloads': translate('ui.kubernetes_job_load'),
  'object-bucket': translate('ui.object_storage_drum'),
  image: translate('ui.image'),
  zone: translate('ui.availability_zone'),
  region: translate('ui.region'),
}

export const inventoryStates: Readonly<Partial<Record<string, string>>> = {
  missing_candidate: translate('ui.missing_pending_confirmation'),
  stale: translate('ui.the_observations_have_expired'),
}

export const resourceStates: Readonly<Partial<Record<string, string>>> = {
  running: translate('ui.running'),
  stopped: translate('ui.stopped'),
  active: translate('ui.run_normal'),
  available: translate('ui.available'),
  creating: translate('ui.creating'),
  deleting: translate('ui.deleting'),
  error: translate('ui.unusual'),
}
